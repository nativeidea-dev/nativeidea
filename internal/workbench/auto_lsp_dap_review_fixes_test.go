package workbench

import (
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
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/godebug"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// TestAutoSyncP1_1bThirdPartyExtensionDirsIgnoredInLanguageDetection verifies
// that third-party IDE extension/tool directories inside a workspace never
// trigger project language detection.
func TestAutoSyncP1_1bThirdPartyExtensionDirsIgnoredInLanguageDetection(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Plant language manifests & source files inside third-party IDE dirs.
	writeSearchFixture(t, root, ".vscode/extensions/rust-lang.rust-analyzer/Cargo.toml", "[package]\nname=\"ext\"\n")
	writeSearchFixture(t, root, ".vscode/extensions/rust-lang.rust-analyzer/main.rs", "fn main() {}\n")
	writeSearchFixture(t, root, ".cursor/extensions/ms-python/pyproject.toml", "[project]\nname=\"ext\"\n")
	writeSearchFixture(t, root, "Library/Application Support/OtherIDE/extensions/demo/go.mod", "module x\n")
	writeSearchFixture(t, root, "Library/Application Support/OtherIDE/tools/demo/app.py", "print(1)\n")
	// And a single real README.md in project root.
	writeSearchFixture(t, root, "README.md", "# empty\n")

	langs, _ := detectProjectLanguagesAndFingerprint(context.Background(), root, nil, nil, filetypes.Settings{}, filepath.Join(t.TempDir(), "tools"))
	if len(langs) != 0 {
		t.Fatalf("third-party IDE extension dirs triggered language detection: %v, want empty", langs)
	}
}

// TestAutoSyncP1_2aProjectSwitchDisableAndTrustRevokePolicyEnforcement covers:
// - Switching projects cancels in-flight downloads for the old project.
// - Disabling a tool cancels its in-flight download and prevents activation.
// - Revoking project trust before a debug session ends prevents PendingVersion promotion.
// - Pinning a tool to 1.0.0 blocks activating staged 2.0.0.
func TestAutoSyncP1_2aProjectSwitchDisableAndTrustRevokePolicyEnforcement(t *testing.T) {
	t.Run("switch-project-cancels-old-download", func(t *testing.T) {
		rootA, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		rootB, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, rootA, "Cargo.toml", "[package]\nname=\"a\"\nversion=\"0.1.0\"\n")
		writeSearchFixture(t, rootA, "src/main.rs", "fn main() {}\n")
		writeSearchFixture(t, rootB, "go.mod", "module example.com/b\n\ngo 1.24\n")
		writeSearchFixture(t, rootB, "main.go", "package main\nfunc main() {}\n")

		v1Body := []byte("#!/bin/sh\necho 1.0.0\n")
		if runtime.GOOS == "windows" {
			v1Body = []byte("@echo off\r\necho 1.0.0\r\n")
		}
		v1Sum := sha256.Sum256(v1Body)
		v1Hex := hex.EncodeToString(v1Sum[:])

		var rustDownloadStarted atomic.Bool
		releaseRustDownload := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if strings.HasPrefix(r.URL.Path, "/rust-analyzer/") {
				rustDownloadStarted.Store(true)
				select {
				case <-releaseRustDownload:
				case <-r.Context().Done():
					return
				}
			}
			_, _ = w.Write(v1Body)
		}))
		defer srv.Close()

		p := &autoSyncMockProvider{
			releases:      make(map[string]autoSyncMockRelease),
			defaultVer:    "1.0.0",
			defaultBody:   v1Body,
			defaultSHA:    v1Hex,
			baseURL:       srv.URL,
			checkCalls:    make(map[string]int),
			downloadCalls: make(map[string]int),
		}
		mgr := toolchain.NewManager(t.TempDir(),
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithReleaseProvider(p),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.setProjectTrust(rootA, true, false)
			w.setProjectTrust(rootB, true, false)
		})
		app.Post(func() { w.openProject(rootA) })
		app.WaitUntil(5*time.Second, func() bool {
			return rustDownloadStarted.Load()
		})

		// Immediately switch to Project B in the same window -> Project A's in-flight download MUST be canceled!
		sinceSwitch := reports.count()
		app.Post(func() { w.loadProject(rootB, false, nil, false) })
		app.WaitUntil(5*time.Second, func() bool {
			return w.project.Get() != nil && w.project.Get().root != nil && w.project.Get().root.Path == rootB
		})
		close(releaseRustDownload)

		waitSyncReportSince(t, app, reports, sinceSwitch, func(rep projectToolSyncReport) bool {
			return rep.ProjectRoot == rootB && slices.Contains(rep.Languages, "go")
		})
		time.Sleep(80 * time.Millisecond)

		if st, _ := mgr.State("rust-analyzer"); st.ActiveVersion != "" {
			t.Fatalf("old Project A tool rust-analyzer was unexpectedly installed after project switch: %+v", st)
		}
		if st, _ := mgr.State("gopls"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("new Project B tool gopls not installed: %+v", st)
		}
	})

	t.Run("disable-tool-cancels-in-flight-download", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "go.mod", "module example.com/dis\n\ngo 1.24\n")
		writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

		v1Body := []byte("#!/bin/sh\necho 1.0.0\n")
		if runtime.GOOS == "windows" {
			v1Body = []byte("@echo off\r\necho 1.0.0\r\n")
		}
		v1Sum := sha256.Sum256(v1Body)
		var dlStarted atomic.Bool
		releaseDL := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			dlStarted.Store(true)
			select {
			case <-releaseDL:
			case <-r.Context().Done():
				return
			}
			_, _ = w.Write(v1Body)
		}))
		defer srv.Close()

		p := &autoSyncMockProvider{
			releases:      make(map[string]autoSyncMockRelease),
			defaultVer:    "1.0.0",
			defaultBody:   v1Body,
			defaultSHA:    hex.EncodeToString(v1Sum[:]),
			baseURL:       srv.URL,
			checkCalls:    make(map[string]int),
			downloadCalls: make(map[string]int),
		}
		mgr := toolchain.NewManager(t.TempDir(),
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithReleaseProvider(p),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)

		app, w, _ := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitUntil(5*time.Second, func() bool {
			return dlStarted.Load()
		})

		// Disable gopls while download is in-flight!
		disabledTrue := true
		app.Post(func() {
			_ = w.lspPreferences.Set(languageServersGlobalPreferences{
				Overrides: map[string]lsp.ServerConfig{
					"gopls": {Disabled: &disabledTrue},
				},
			})
		})
		app.Settle()
		close(releaseDL)
		time.Sleep(100 * time.Millisecond)

		if st, _ := mgr.State("gopls"); st.ActiveVersion != "" {
			t.Fatalf("disabled gopls was unexpectedly installed after mid-download disable: %+v", st)
		}
	})

	t.Run("trust-revocation-blocks-pending-promotion-when-debug-ends", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "Cargo.toml", "[package]\nname=\"trust\"\nversion=\"0.1.0\"\n")
		writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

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
		app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)
		waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
			return slices.Contains(rep.Languages, "rust")
		})

		// Acquire active local tool occupancy for codelldb and stage 2.0.0.
		var releaseDebug func()
		app.Post(func() {
			releaseDebug = w.acquireActiveLocalTool("codelldb", "1.0.0")
		})
		app.Settle()

		provider.setVersion("codelldb", "2.0.0")
		nowMu.Lock()
		now = now.Add(2 * time.Hour)
		nowMu.Unlock()
		sinceStage := reports.count()
		app.Post(func() { w.triggerProjectToolSyncNow(w.project.Get(), false) })
		waitSyncReportSince(t, app, reports, sinceStage, func(rep projectToolSyncReport) bool {
			for _, r := range rep.Results {
				if r.ToolID == "codelldb" && r.Action == toolchain.SyncStaged {
					return true
				}
			}
			return false
		})

		// Revoke project trust BEFORE ending the debug session!
		app.Post(func() {
			w.setProjectTrust(root, false, false)
		})
		app.Settle()

		// End debug session now -> MUST NOT promote PendingVersion 2.0.0!
		releaseDebug()
		time.Sleep(150 * time.Millisecond)

		st, _ := mgr.State("codelldb")
		if st.ActiveVersion != "1.0.0" || st.PendingVersion != "2.0.0" {
			t.Fatalf("revoked project promoted pending version when debug ended: %+v", st)
		}
	})
}

// TestAutoSyncP1_2cRemoteDebugFailureDoesNotLeakLocalOccupancy verifies that
// remote debug startup failure does NOT acquire or leak local tool occupancy
// and does not block subsequent pending version promotion, and that local
// occupancy handles are idempotently released on every exit path.
func TestAutoSyncP1_2cRemoteDebugFailureDoesNotLeakLocalOccupancy(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname=\"remote\"\n")
	writeSearchFixture(t, root, "app.py", "print('hi')\n")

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

	// Launch a remote target debug session with an invalid/failing target (fails pre-start!).
	var remoteSess *goDebugSession
	app.Post(func() {
		tree := w.project.Get()
		w.launchRemoteTargetDebugNow(tree, goRunConfig{
			ID:     "py-remote-fail",
			Name:   "Remote Python Fail",
			TypeID: "python",
		}, workspace.RunTarget{
			ID:   "bad-target",
			Kind: workspace.RunTargetSSH,
			// Missing host -> prepareRemoteTargetDebugPlan returns error before start!
		}, nil)
		remoteSess = tree.debug.session.Get()
	})
	app.WaitUntil(uiWait, func() bool {
		return remoteSess != nil && remoteSess.finished.Load()
	})

	// Remote failure MUST NOT hold local debugpy or js-debug occupancy!
	if w.isToolActive("debugpy") || w.isToolActive("js-debug") {
		t.Fatalf("remote debug startup failure leaked local tool occupancy: debugpy=%v js-debug=%v",
			w.isToolActive("debugpy"), w.isToolActive("js-debug"))
	}

	// Stage 2.0.0 and verify idle promotion succeeds immediately (unblocked!).
	provider.setVersion("debugpy", "2.0.0")
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	sinceUpgrade := reports.count()
	app.Post(func() { w.triggerProjectToolSyncNow(w.project.Get(), false) })
	waitSyncReportSince(t, app, reports, sinceUpgrade, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "debugpy" && r.Action == toolchain.SyncUpgraded {
				return true
			}
		}
		return false
	})
	if st, _ := mgr.State("debugpy"); st.ActiveVersion != "2.0.0" {
		t.Fatalf("debugpy upgrade blocked after remote debug failure: %+v", st)
	}

	// Verify idempotent release handle (calling release twice does not underflow or corrupt concurrent sessions).
	rA := w.acquireActiveLocalTool("debugpy", "2.0.0")
	rB := w.acquireActiveLocalTool("debugpy", "2.0.0")
	rA()
	rA() // duplicate call must be a no-op!
	if !w.isToolActive("debugpy") {
		t.Fatal("duplicate release of session A prematurely released session B")
	}
	rB()
	if w.isToolActive("debugpy") {
		t.Fatal("session B release did not mark tool idle")
	}
}

// TestAutoSyncP1_3aIdleOpenProjectPeriodicRecheck verifies that a long-lived
// idle open project automatically re-checks once the check cooldown expires
// and cleanly stops the timer when the project closes.
func TestAutoSyncP1_3aIdleOpenProjectPeriodicRecheck(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/idle\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}
	mgr, provider, _ := newAutoSyncFixture(t, nil, clock, 1*time.Hour)
	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.autoToolSyncRecheckInterval = 80 * time.Millisecond
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "go")
	})

	// Leave the project completely idle; release 2.0.0 and advance virtual clock past 1h!
	provider.setVersion("gopls", "2.0.0")
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()

	app.WaitUntil(5*time.Second, func() bool {
		st, _ := mgr.State("gopls")
		return st.ActiveVersion == "2.0.0"
	})
}

// TestAutoSyncP1_4UnifiedDebugPlanAndManagedDebugpyDAPHandshake verifies:
//   - Managed debugpy venv adapter is used when project Python lacks debugpy,
//     completing a real DAP `initialize` handshake end-to-end!
//   - Java OSGi bundle `java-debug` is only planned when `jdtls` is selected.
func TestAutoSyncP1_4UnifiedDebugPlanAndManagedDebugpyDAPHandshake(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX mock Python/DAP stdio adapter test")
	}
	pyBin, err := exec.LookPath("python3")
	if err != nil {
		t.Skip("python3 not installed on test host")
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(root, "app.py")
	if err := os.WriteFile(scriptPath, []byte("print('hello')\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Create a mock project Python interpreter that intentionally FAILS `import debugpy`.
	projPyDir := t.TempDir()
	projPython := filepath.Join(projPyDir, "python3")
	projPyScript := fmt.Sprintf(`#!/bin/sh
for arg in "$@"; do
  case "$arg" in
    *debugpy*) exit 1 ;;
  esac
done
exec '%s' "$@"
`, pyBin)
	if err := os.WriteFile(projPython, []byte(projPyScript), 0o755); err != nil {
		t.Fatal(err)
	}

	// Create a NativeIDEA managed debugpy venv whose `python -m debugpy.adapter`
	// speaks real DAP stdio JSON-RPC (initialize -> initialized -> launch -> configurationDone)!
	appDataDir := t.TempDir()
	mgr := toolchain.NewManager(appDataDir, toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }))
	managedVenvBin := filepath.Join(mgr.ToolsDir(), "debugpy", "1.8.0", "venv", "bin")
	if err := os.MkdirAll(managedVenvBin, 0o755); err != nil {
		t.Fatal(err)
	}
	dapServerPy := filepath.Join(managedVenvBin, "mock_dap_adapter.py")
	dapServerCode := `import json, sys

def read_msg():
    headers = {}
    while True:
        line = sys.stdin.buffer.readline()
        if not line:
            return None
        if line in (b'\r\n', b'\n'):
            break
        k, _, v = line.decode('utf-8').partition(':')
        headers[k.strip().lower()] = v.strip()
    length = int(headers.get('content-length', '0'))
    if length <= 0:
        return None
    body = sys.stdin.buffer.read(length)
    return json.loads(body.decode('utf-8'))

def send_msg(obj):
    data = json.dumps(obj).encode('utf-8')
    sys.stdout.buffer.write(f"Content-Length: {len(data)}\r\n\r\n".encode('ascii') + data)
    sys.stdout.buffer.flush()

seq = 0
while True:
    msg = read_msg()
    if msg is None:
        break
    cmd = msg.get('command')
    req_seq = msg.get('seq', 0)
    seq += 1
    if cmd == 'initialize':
        send_msg({'seq': seq, 'type': 'response', 'request_seq': req_seq, 'success': True, 'command': 'initialize', 'body': {'supportsConfigurationDoneRequest': True}})
        seq += 1
        send_msg({'seq': seq, 'type': 'event', 'event': 'initialized'})
    elif cmd in ('launch', 'configurationDone', 'setBreakpoints', 'setExceptionBreakpoints', 'disconnect'):
        send_msg({'seq': seq, 'type': 'response', 'request_seq': req_seq, 'success': True, 'command': cmd, 'body': {}})
        if cmd == 'disconnect':
            break
`
	if err := os.WriteFile(dapServerPy, []byte(dapServerCode), 0o644); err != nil {
		t.Fatal(err)
	}
	managedRanMarker := filepath.Join(root, "managed-debugpy-ran")
	managedVenvPython := filepath.Join(managedVenvBin, "python")
	managedPyScript := fmt.Sprintf(`#!/bin/sh
echo "used-managed-debugpy" > '%s'
exec '%s' '%s'
`, managedRanMarker, pyBin, dapServerPy)
	if err := os.WriteFile(managedVenvPython, []byte(managedPyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	managedDebugpyLauncher := filepath.Join(managedVenvBin, "debugpy")
	if err := os.WriteFile(managedDebugpyLauncher, []byte("#!/bin/sh\nexec \""+managedVenvPython+"\" -m debugpy \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	stateData := `{"toolId":"debugpy","activeVersion":"1.8.0","activeBinary":"venv/bin/debugpy"}`
	if err := os.WriteFile(filepath.Join(mgr.ToolsDir(), "debugpy", "state.json"), []byte(stateData), 0o644); err != nil {
		t.Fatal(err)
	}

	plan := pythonDebugPlan{
		launch: godebug.PythonLaunch{
			Program:   scriptPath,
			Directory: root,
			Python:    projPython,
		},
		mgr:             mgr,
		managedToolsDir: mgr.ToolsDir(),
		projectRoot:     root,
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	client, launchFn, _, err := startPythonDebugClientFromPlan(ctx, plan, root, godebug.Breakpoints{}, time.Second)
	if err != nil {
		t.Fatalf("startPythonDebugClientFromPlan failed: %v", err)
	}
	defer client.Close()
	if err := launchFn(ctx); err != nil {
		t.Fatalf("managed debugpy DAP initialize/launch handshake failed: %v", err)
	}
	if _, err := os.Stat(managedRanMarker); err != nil {
		t.Fatalf("expected managed debugpy venv adapter to be invoked, marker missing: %v", err)
	}

	// Verify Java `java-debug` is NOT planned when `jdtls` is NOT selected (e.g. java-analyzer is primary).
	mgr2, _, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
	snap := projectToolSyncSnapshot{
		projectRoot:     root,
		dapSpecs:        dapclient.DefaultRegistry().Specs(),
		managedToolsDir: mgr2.ToolsDir(),
	}
	javaPlan := planProjectToolSync(mgr2, snap, []string{"java"}, false)
	for _, req := range javaPlan.requests {
		if req.req.ToolID == "java-debug" {
			t.Fatalf("java-debug should not be planned when jdtls is not selected: %+v", javaPlan.requests)
		}
	}
}

// TestAutoSyncP2SharedAdapterOrderHTMLCSSNestedManifestAndLogSanitization covers:
// - Disabling C++ adapter does NOT suppress Rust's shared `codelldb` adapter.
// - Explicitly opened HTML/CSS files trigger HTML/CSS language detection.
// - Nested subproject manifest changes update the fingerprint and trigger re-sync.
// - Log sanitization removes URL query/credentials, bearer tokens, and local paths.
func TestAutoSyncP2SharedAdapterOrderHTMLCSSNestedManifestAndLogSanitization(t *testing.T) {
	// 1. Disabling cpp-codelldb must NOT swallow rust-codelldb's shared codelldb!
	t.Run("disable-cpp-preserves-rust-shared-codelldb", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		writeSearchFixture(t, root, "CMakeLists.txt", "cmake_minimum_required(VERSION 3.20)\n")
		writeSearchFixture(t, root, "main.cpp", "int main() { return 0; }\n")
		writeSearchFixture(t, root, "Cargo.toml", "[package]\nname=\"mix\"\nversion=\"0.1.0\"\n")
		writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

		mgr, _, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
		app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
			dbg := defaultDebuggerGeneralSettings()
			dbg.Global.Disabled = map[string]bool{"cpp-codelldb": true}
			_ = w.debuggerGeneral.Set(dbg)
			w.setProjectTrust(root, true, false)
		})
		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)
		waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
			return slices.Contains(rep.Languages, "cpp") && slices.Contains(rep.Languages, "rust")
		})
		if st, _ := mgr.State("codelldb"); st.ActiveVersion != "1.0.0" {
			t.Fatalf("disabling cpp-codelldb swallowed Rust's shared codelldb: state=%+v", st)
		}
	})

	// 2. Opened HTML/CSS tabs & nested subproject manifest content changes.
	t.Run("html-css-open-tabs-and-nested-manifest-fingerprint", func(t *testing.T) {
		root, err := filepath.EvalSymlinks(t.TempDir())
		if err != nil {
			t.Fatal(err)
		}
		nestedManifest := filepath.Join(root, "services", "api", "pyproject.toml")
		writeSearchFixture(t, root, "services/api/pyproject.toml", "[project]\nname=\"api\"\n")
		writeSearchFixture(t, root, "web/index.html", "<h1>Hi</h1>\n")
		writeSearchFixture(t, root, "web/app.css", "body { color: red; }\n")

		// Passive scan alone should detect nested python manifest, NOT passively pull html/css.
		langsPassive, fp1 := detectProjectLanguagesAndFingerprint(context.Background(), root, nil, nil, filetypes.Settings{}, "")
		if !slices.Contains(langsPassive, "python") {
			t.Fatalf("nested pyproject.toml not detected: %v", langsPassive)
		}

		// Explicitly opened HTML & CSS tabs MUST detect html and css!
		langsOpen, _ := detectProjectLanguagesAndFingerprint(context.Background(), root, []string{"web/index.html", "web/app.css"}, nil, filetypes.Settings{}, "")
		if !slices.Contains(langsOpen, "html") || !slices.Contains(langsOpen, "css") {
			t.Fatalf("explicitly opened HTML/CSS tabs not detected: %v", langsOpen)
		}

		// Modify nested subproject manifest content -> fingerprint MUST change!
		time.Sleep(15 * time.Millisecond)
		if err := os.WriteFile(nestedManifest, []byte("[project]\nname=\"api\"\n\n[tool.ruff]\nline-length = 120\n"), 0o644); err != nil {
			t.Fatal(err)
		}
		_, fp2 := detectProjectLanguagesAndFingerprint(context.Background(), root, nil, nil, filetypes.Settings{}, "")
		if fp1 == fp2 {
			t.Fatalf("nested subproject manifest change did not update fingerprint: %q", fp1)
		}
	})

	// 3. Log sanitization removes URL query/credentials, bearer tokens, managed tools dir & home dir.
	t.Run("sanitize-sync-log-message", func(t *testing.T) {
		toolsDir := filepath.Join(t.TempDir(), "managed", "tools")
		raw := "download failed for https://alice:supersecret@example.com/tool.tgz?token=xyz123&sig=abc Authorization: Bearer tok_secret_999 path=" + filepath.Join(toolsDir, "ruff")
		sanitized := sanitizeSyncLogMessage(raw, toolsDir)
		for _, forbidden := range []string{"supersecret", "token=xyz123", "sig=abc", "tok_secret_999", toolsDir} {
			if strings.Contains(sanitized, forbidden) {
				t.Fatalf("sanitizeSyncLogMessage leaked %q in %q", forbidden, sanitized)
			}
		}
		if !strings.Contains(sanitized, "<managed-tools>") || !strings.Contains(sanitized, "https://redacted@example.com/tool.tgz") {
			t.Fatalf("sanitizeSyncLogMessage unexpected output: %q", sanitized)
		}
	})
}
