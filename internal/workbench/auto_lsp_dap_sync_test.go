package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

type autoSyncMockRelease struct {
	version    string
	body       []byte
	sha256     string
	format     toolchain.ArchiveFormat
	statusCode int
	err        error
}

type autoSyncMockProvider struct {
	mu            sync.Mutex
	releases      map[string]autoSyncMockRelease
	defaultVer    string
	defaultBody   []byte
	defaultSHA    string
	baseURL       string
	checkCalls    map[string]int
	downloadCalls map[string]int
}

func (p *autoSyncMockProvider) AllowedDownloadHosts() []string {
	if p == nil || p.baseURL == "" {
		return nil
	}
	return []string{p.baseURL}
}

func makeAutoSyncZipPayload(t *testing.T, relPath string, content []byte) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	f, err := zw.Create(relPath)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.Write(content); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	return buf.Bytes()
}

func newAutoSyncFixture(t *testing.T, pathTools map[string]string, clock func() time.Time, checkInterval time.Duration) (*toolchain.Manager, *autoSyncMockProvider, string) {
	t.Helper()
	v1Body := []byte("#!/bin/sh\necho 1.0.0\n")
	v1Sum := sha256.Sum256(v1Body)
	jsDebugZip := makeAutoSyncZipPayload(t, "js-debug/src/dapDebugServer.js", []byte("// mock js-debug 1.0.0\n"))
	jsDebugSum := sha256.Sum256(jsDebugZip)

	p := &autoSyncMockProvider{
		releases: map[string]autoSyncMockRelease{
			"js-debug": {
				version: "1.0.0",
				body:    jsDebugZip,
				sha256:  hex.EncodeToString(jsDebugSum[:]),
				format:  toolchain.ArchiveZip,
			},
		},
		defaultVer:    "1.0.0",
		defaultBody:   v1Body,
		defaultSHA:    hex.EncodeToString(v1Sum[:]),
		checkCalls:    make(map[string]int),
		downloadCalls: make(map[string]int),
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		toolID := strings.TrimPrefix(r.URL.Path, "/")
		if idx := strings.IndexByte(toolID, '/'); idx >= 0 {
			toolID = toolID[:idx]
		}
		p.mu.Lock()
		p.downloadCalls[toolID]++
		rel, ok := p.releases[toolID]
		body := p.defaultBody
		status := 0
		if ok {
			body = rel.body
			status = rel.statusCode
		}
		p.mu.Unlock()
		if status >= 400 {
			http.Error(w, "mock failure", status)
			return
		}
		_, _ = w.Write(body)
	}))
	t.Cleanup(srv.Close)
	p.baseURL = srv.URL

	appDataDir := t.TempDir()
	opts := []toolchain.Option{
		toolchain.WithHTTPClient(srv.Client()),
		toolchain.WithReleaseProvider(p),
		toolchain.WithLookPath(func(name string) (string, error) {
			if pathTools != nil {
				if found, ok := pathTools[name]; ok {
					return found, nil
				}
			}
			return "", os.ErrNotExist
		}),
	}
	if clock != nil {
		opts = append(opts, toolchain.WithClock(clock))
	}
	if checkInterval > 0 {
		opts = append(opts, toolchain.WithCheckInterval(checkInterval))
	}
	opts = append(opts, toolchain.WithFailureCooldown(30*time.Minute))
	mgr := toolchain.NewManager(appDataDir, opts...)
	return mgr, p, appDataDir
}

func (p *autoSyncMockProvider) setVersion(toolID, version string) {
	body := []byte("#!/bin/sh\necho " + toolID + "-" + version + "\n")
	sum := sha256.Sum256(body)
	p.mu.Lock()
	p.releases[toolID] = autoSyncMockRelease{
		version: version,
		body:    body,
		sha256:  hex.EncodeToString(sum[:]),
		format:  toolchain.ArchiveRaw,
	}
	p.mu.Unlock()
}

func (p *autoSyncMockProvider) setFailure(toolID string, rel autoSyncMockRelease) {
	p.mu.Lock()
	p.releases[toolID] = rel
	p.mu.Unlock()
}

func (p *autoSyncMockProvider) downloads(toolID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.downloadCalls[toolID]
}

func (p *autoSyncMockProvider) checks(toolID string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.checkCalls[toolID]
}

func (p *autoSyncMockProvider) allDownloadedTools() []string {
	p.mu.Lock()
	defer p.mu.Unlock()
	var out []string
	for id, n := range p.downloadCalls {
		if n > 0 {
			out = append(out, id)
		}
	}
	slices.Sort(out)
	return out
}

func (p *autoSyncMockProvider) LatestRelease(ctx context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
	if err := ctx.Err(); err != nil {
		return toolchain.ReleaseInfo{}, err
	}
	p.mu.Lock()
	p.checkCalls[spec.ID]++
	rel, ok := p.releases[spec.ID]
	ver := p.defaultVer
	sha := p.defaultSHA
	format := toolchain.ArchiveRaw
	var relErr error
	if ok {
		ver = rel.version
		sha = rel.sha256
		format = rel.format
		relErr = rel.err
	}
	baseURL := p.baseURL
	p.mu.Unlock()
	if relErr != nil {
		return toolchain.ReleaseInfo{}, relErr
	}
	if ver == "" {
		ver = "1.0.0"
	}
	suffix := spec.ID
	if format == toolchain.ArchiveZip {
		suffix += ".zip"
	}
	return toolchain.ReleaseInfo{
		Version: ver,
		Asset: &toolchain.ReleaseAsset{
			Version:    ver,
			URL:        baseURL + "/" + spec.ID + "/" + ver + "/" + suffix,
			SHA256:     sha,
			Format:     format,
			BinaryName: spec.BinaryName,
		},
	}, nil
}

type syncReportLog struct {
	mu      sync.Mutex
	entries []projectToolSyncReport
}

func (l *syncReportLog) append(rep projectToolSyncReport) {
	l.mu.Lock()
	l.entries = append(l.entries, rep)
	l.mu.Unlock()
}

func (l *syncReportLog) count() int {
	l.mu.Lock()
	defer l.mu.Unlock()
	return len(l.entries)
}

func (l *syncReportLog) findSince(since int, pred func(projectToolSyncReport) bool) (projectToolSyncReport, bool) {
	l.mu.Lock()
	defer l.mu.Unlock()
	for i := since; i < len(l.entries); i++ {
		if pred == nil || pred(l.entries[i]) {
			return l.entries[i], true
		}
	}
	return projectToolSyncReport{}, false
}

func startAutoSyncWorkbench(
	t *testing.T,
	mgr *toolchain.Manager,
	configure func(w *workbench),
) (*nsgotest.App, *workbench, *syncReportLog) {
	t.Helper()
	reports := &syncReportLog{}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.autoToolSyncForTest = true
		w.autoToolSyncDebounce = 25 * time.Millisecond
		w.autoToolSyncWatchInterval = 60 * time.Millisecond
		w.autoToolSyncOnDone = func(rep projectToolSyncReport) {
			reports.append(rep)
		}
		if configure != nil {
			configure(w)
		}
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))
	return app, w, reports
}

func waitSyncReportSince(t *testing.T, app *nsgotest.App, reports *syncReportLog, since int, pred func(projectToolSyncReport) bool) projectToolSyncReport {
	t.Helper()
	var matched projectToolSyncReport
	app.WaitUntil(8*time.Second, func() bool {
		if rep, ok := reports.findSince(since, pred); ok {
			matched = rep
			return true
		}
		return false
	})
	return matched
}

func TestAutoSyncMultiLanguageProjectAndManifestChangeDebounce(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	// Start with Go + Python + README.md (README.md must NOT install marksman!).
	writeSearchFixture(t, root, "go.mod", "module example.com/multi\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = \"demo\"\n")
	writeSearchFixture(t, root, "app.py", "def hi():\n    return 1\n")
	writeSearchFixture(t, root, "README.md", "# Multi-language project\n")

	mgr, provider, _ := newAutoSyncFixture(t, nil, nil, 24*time.Hour)
	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)

	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "go") && slices.Contains(rep.Languages, "python")
	})

	// Required tools for Go + Python MUST be installed.
	// P1-4: Go local debugging uses built-in in-process Delve, so external `dlv` MUST NOT be auto-downloaded.
	for _, want := range []string{"gopls", "basedpyright", "debugpy"} {
		st, err := mgr.State(want)
		if err != nil || st.ActiveVersion != "1.0.0" {
			t.Fatalf("expected required tool %q to be installed at 1.0.0, got state=%+v err=%v", want, st, err)
		}
	}
	// Unrelated languages AND redundant external dlv MUST NOT be installed or downloaded!
	for _, unwanted := range []string{
		"dlv",
		"rust-analyzer", "codelldb", "vtsls", "js-debug", "java-analyzer", "java-debug",
		"clangd", "zls", "roslyn", "netcoredbg", "php-debug", "rdbg", "ruff", "taplo", "marksman",
	} {
		if provider.downloads(unwanted) != 0 {
			t.Fatalf("unrelated/redundant tool %q was unexpectedly downloaded (%d times)", unwanted, provider.downloads(unwanted))
		}
	}

	// Now dynamically add Cargo.toml + package.json + tsconfig.json + [tool.ruff] into pyproject.toml!
	sinceAdd := reports.count()
	goDownloadsBefore := provider.downloads("gopls")
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"demo\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")
	writeSearchFixture(t, root, "package.json", "{\"name\":\"demo\"}\n")
	writeSearchFixture(t, root, "tsconfig.json", "{}\n")
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = \"demo\"\n\n[tool.ruff]\nline-length = 100\n")

	waitSyncReportSince(t, app, reports, sinceAdd, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "rust") && slices.Contains(rep.Languages, "typescript")
	})

	for _, added := range []string{"rust-analyzer", "codelldb", "vtsls", "js-debug", "ruff"} {
		st, err := mgr.State(added)
		if err != nil || st.ActiveVersion != "1.0.0" {
			t.Fatalf("expected newly detected tool %q to be installed, got state=%+v err=%v", added, st, err)
		}
	}
	// Previously installed tools MUST NOT be re-downloaded!
	if provider.downloads("gopls") != goDownloadsBefore || provider.downloads("dlv") != 0 {
		t.Fatalf("already-installed Go tools were re-downloaded or redundant dlv downloaded: gopls=%d dlv=%d",
			provider.downloads("gopls"), provider.downloads("dlv"))
	}
}

func TestAutoSyncPartiallyMissingUpToDateAndRepeatedProjectOpens(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"partial\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	mgr, provider, _ := newAutoSyncFixture(t, nil, clock, 24*time.Hour)

	// Pre-install rust-analyzer (1.0.0) while codelldb is missing.
	raSpec, _ := toolchain.LookupSpec("rust-analyzer")
	if _, err := mgr.InstallLatest(context.Background(), raSpec, nil); err != nil {
		t.Fatalf("pre-install rust-analyzer: %v", err)
	}
	raDownloadsBefore := provider.downloads("rust-analyzer")

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)

	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "rust")
	})

	// Only missing codelldb should have been downloaded; already-latest rust-analyzer must have 0 extra downloads.
	if provider.downloads("codelldb") != 1 {
		t.Fatalf("codelldb downloads = %d, want 1", provider.downloads("codelldb"))
	}
	if provider.downloads("rust-analyzer") != raDownloadsBefore {
		t.Fatalf("already-latest rust-analyzer was re-downloaded: %d -> %d", raDownloadsBefore, provider.downloads("rust-analyzer"))
	}

	// Reopen project & burst-trigger resyncs -> cooldown + dedup means ZERO duplicate downloads or checks!
	raChecksBefore := provider.checks("rust-analyzer")
	lldbChecksBefore := provider.checks("codelldb")
	sinceBurst := reports.count()
	app.Post(func() {
		tree := w.project.Get()
		w.triggerProjectToolSyncNow(tree, false)
		w.triggerProjectToolSyncNow(tree, false)
		w.triggerProjectToolSyncNow(tree, false)
	})
	waitSyncReportSince(t, app, reports, sinceBurst, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "rust")
	})

	// Also reopen project fresh.
	sinceReopen := reports.count()
	app.Post(func() { w.openProject(root) })
	app.Settle()
	app.Post(func() { w.triggerProjectToolSyncNow(w.project.Get(), false) })
	waitSyncReportSince(t, app, reports, sinceReopen, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "rust")
	})

	if provider.downloads("rust-analyzer") != raDownloadsBefore || provider.downloads("codelldb") != 1 {
		t.Fatalf("repeated opens/triggers caused duplicate downloads: ra=%d codelldb=%d",
			provider.downloads("rust-analyzer"), provider.downloads("codelldb"))
	}
	if provider.checks("rust-analyzer") != raChecksBefore || provider.checks("codelldb") != lldbChecksBefore {
		t.Fatalf("cooldown did not prevent redundant update checks on reopen: ra=%d->%d codelldb=%d->%d",
			raChecksBefore, provider.checks("rust-analyzer"), lldbChecksBefore, provider.checks("codelldb"))
	}
}

type inMemPipeStream struct {
	io.Reader
	io.WriteCloser
	extraClose func()
}

func (s inMemPipeStream) Close() error {
	err := s.WriteCloser.Close()
	if s.extraClose != nil {
		s.extraClose()
	}
	return err
}

func newFakeRunningLSPSession(t *testing.T, root string, spec lsp.ServerSpec, exe string, onState func(string, lsp.SessionState, error)) (*lsp.Session, func()) {
	t.Helper()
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

	serverConn := lsp.NewConn(inMemPipeStream{Reader: c2sR, WriteCloser: s2cW, extraClose: shutdown}, func(_ context.Context, method string, _ json.RawMessage, hasID bool) (any, error) {
		switch method {
		case "initialize":
			return map[string]any{"capabilities": map[string]any{}}, nil
		case "shutdown":
			return nil, nil
		default:
			if hasID {
				return nil, nil
			}
			return nil, nil
		}
	})
	t.Cleanup(func() { _ = serverConn.Close() })

	sess := lsp.NewSession(lsp.SessionOptions{
		Root:       root,
		Spec:       spec,
		Executable: exe,
		Trusted:    func() bool { return true },
		StreamOpener: func(context.Context) (io.ReadWriteCloser, func(), error) {
			return inMemPipeStream{Reader: s2cR, WriteCloser: c2sW, extraClose: shutdown}, shutdown, nil
		},
		OnStateChange: onState,
	})
	if _, err := sess.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("start fake LSP session: %v", err)
	}
	return sess, shutdown
}

func TestAutoSyncUpgradeSuccessAndSessionSafeStagingForLSPAndDAP(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"demo\"\nversion = \"0.1.0\"\n")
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

	// 1. Open Rust project -> installs rust-analyzer 1.0.0 and codelldb 1.0.0.
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:Cargo.toml", uiWait)
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "rust")
	})

	raState, _ := mgr.State("rust-analyzer")
	lldbState, _ := mgr.State("codelldb")
	if raState.ActiveVersion != "1.0.0" || lldbState.ActiveVersion != "1.0.0" {
		t.Fatalf("initial Rust versions = ra:%q lldb:%q, want 1.0.0", raState.ActiveVersion, lldbState.ActiveVersion)
	}

	// 2. Start BOTH an active LSP session (rust-analyzer) AND an active DAP session (rust-codelldb).
	raSpec := lsp.ServerSpec{ID: "rust-analyzer", Name: "rust-analyzer", ToolID: "rust-analyzer", Languages: []string{"rust"}, Role: lsp.RolePrimary}
	raRes := mgr.Resolve(toolchain.ToolSpec{ID: "rust-analyzer", BinaryName: "rust-analyzer"}, toolchain.ResolveOptions{})
	var lspSession *lsp.Session
	var dbgSession *goDebugSession
	app.Post(func() {
		tree := w.project.Get()
		lspSession, _ = newFakeRunningLSPSession(t, root, raSpec, raRes.Path, func(id string, state lsp.SessionState, _ error) {
			if state == lsp.StateStopped || state == lsp.StateIdle || state == lsp.StateFailed {
				w.tryActivatePendingToolsAsync("rust-analyzer")
			}
		})
		tree.lsp.router.AddSession(lspSession)

		dbgSession = &goDebugSession{
			adapterID: "rust-codelldb",
			active:    core.NewSignal(w.cx, true),
		}
		w.trackActiveDebugSession(dbgSession)
	})
	app.Settle()

	if !w.isToolActive("rust-analyzer") || !w.isToolActive("codelldb") {
		t.Fatalf("expected both rust-analyzer and codelldb to report active: ra=%v lldb=%v",
			w.isToolActive("rust-analyzer"), w.isToolActive("codelldb"))
	}

	// 3. Release v2.0.0 for both tools and advance clock past cooldown -> MUST stage (NOT kill active sessions!).
	provider.setVersion("rust-analyzer", "2.0.0")
	provider.setVersion("codelldb", "2.0.0")
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()

	sinceStage := reports.count()
	app.Post(func() { w.triggerProjectToolSyncNow(w.project.Get(), false) })
	rep := waitSyncReportSince(t, app, reports, sinceStage, func(rep projectToolSyncReport) bool {
		return len(rep.Results) > 0
	})
	for _, r := range rep.Results {
		if (r.ToolID == "rust-analyzer" || r.ToolID == "codelldb") && r.Action != toolchain.SyncStaged {
			t.Fatalf("active tool %q action = %q, want SyncStaged", r.ToolID, r.Action)
		}
	}

	// Verify active LSP session is STILL StateRunning (never killed!) and active versions remain 1.0.0 with 2.0.0 pending.
	if st, _ := lspSession.State(); st != lsp.StateRunning {
		t.Fatalf("active LSP session state = %q, want StateRunning (must not be interrupted)", st)
	}
	if dbgSession.finished.Load() {
		t.Fatal("active DAP debug session was unexpectedly terminated")
	}
	raState, _ = mgr.State("rust-analyzer")
	lldbState, _ = mgr.State("codelldb")
	if raState.ActiveVersion != "1.0.0" || raState.PendingVersion != "2.0.0" {
		t.Fatalf("rust-analyzer staged state = active:%q pending:%q", raState.ActiveVersion, raState.PendingVersion)
	}
	if lldbState.ActiveVersion != "1.0.0" || lldbState.PendingVersion != "2.0.0" {
		t.Fatalf("codelldb staged state = active:%q pending:%q", lldbState.ActiveVersion, lldbState.PendingVersion)
	}

	// 4. End both sessions -> staged 2.0.0 activates automatically with ZERO re-downloads!
	raDownloadsBefore := provider.downloads("rust-analyzer")
	lldbDownloadsBefore := provider.downloads("codelldb")
	lspSession.Stop(context.Background())
	dbgSession.markFinished()

	app.WaitUntil(uiWait, func() bool {
		s1, _ := mgr.State("rust-analyzer")
		s2, _ := mgr.State("codelldb")
		return s1.ActiveVersion == "2.0.0" && s1.PendingVersion == "" &&
			s2.ActiveVersion == "2.0.0" && s2.PendingVersion == ""
	})
	if provider.downloads("rust-analyzer") != raDownloadsBefore || provider.downloads("codelldb") != lldbDownloadsBefore {
		t.Fatalf("activating staged versions triggered duplicate downloads: ra=%d->%d lldb=%d->%d",
			raDownloadsBefore, provider.downloads("rust-analyzer"),
			lldbDownloadsBefore, provider.downloads("codelldb"))
	}

	// Confirm promoted v2.0.0 healthy before testing the next idle auto-upgrade.
	mgr.ConfirmVersionHealthy("rust-analyzer", "2.0.0")
	mgr.ConfirmVersionHealthy("codelldb", "2.0.0")

	// 5. Idle upgrade (v2.0.0 -> v3.0.0 with NO active sessions) upgrades immediately.
	provider.setVersion("rust-analyzer", "3.0.0")
	provider.setVersion("codelldb", "3.0.0")
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	sinceIdleUpgrade := reports.count()
	app.Post(func() { w.triggerProjectToolSyncNow(w.project.Get(), false) })
	waitSyncReportSince(t, app, reports, sinceIdleUpgrade, func(rep projectToolSyncReport) bool {
		for _, r := range rep.Results {
			if r.ToolID == "rust-analyzer" && r.Action == toolchain.SyncUpgraded {
				return true
			}
		}
		return false
	})
	raState, _ = mgr.State("rust-analyzer")
	lldbState, _ = mgr.State("codelldb")
	if raState.ActiveVersion != "3.0.0" || raState.PreviousVersion != "2.0.0" {
		t.Fatalf("idle upgrade rust-analyzer = %+v, want active=3.0.0 prev=2.0.0", raState)
	}
	if lldbState.ActiveVersion != "3.0.0" || lldbState.PreviousVersion != "2.0.0" {
		t.Fatalf("idle upgrade codelldb = %+v, want active=3.0.0 prev=2.0.0", lldbState)
	}
}

func TestAutoSyncUpgradeFailureAndOfflineFallbackSilentAndSafe(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/offline\n\ngo 1.24\n")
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
		w.setProjectTrust(root, true, false)
	})

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)
	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "go")
	})

	goplsSpec, _ := toolchain.LookupSpec("gopls")
	origRes := mgr.Resolve(goplsSpec, toolchain.ResolveOptions{})
	origData, err := os.ReadFile(origRes.Path)
	if err != nil || origRes.Version != "1.0.0" {
		t.Fatalf("initial gopls resolution = %+v err=%v", origRes, err)
	}

	// Simulate offline / HTTP 500 / bad checksum / corrupt zip across updates.
	failures := []struct {
		name string
		rel  autoSyncMockRelease
	}{
		{"offline", autoSyncMockRelease{err: errors.New("offline")}},
		{"http500", autoSyncMockRelease{version: "2.0.0", statusCode: http.StatusInternalServerError, format: toolchain.ArchiveRaw}},
		{"badsha", autoSyncMockRelease{version: "2.0.0", body: []byte("corrupt"), sha256: strings.Repeat("a", 64), format: toolchain.ArchiveRaw}},
		{"badzip", func() autoSyncMockRelease {
			b := []byte("not-a-zip")
			sum := sha256.Sum256(b)
			return autoSyncMockRelease{version: "2.0.0", body: b, sha256: hex.EncodeToString(sum[:]), format: toolchain.ArchiveZip}
		}()},
	}

	for _, tc := range failures {
		provider.setFailure("gopls", tc.rel)
		provider.setFailure("dlv", tc.rel)
		nowMu.Lock()
		now = now.Add(2 * time.Hour)
		nowMu.Unlock()

		sinceFail := reports.count()
		app.Post(func() { w.triggerProjectToolSyncNow(w.project.Get(), false) })
		waitSyncReportSince(t, app, reports, sinceFail, func(rep projectToolSyncReport) bool {
			return len(rep.Results) > 0
		})

		afterRes := mgr.Resolve(goplsSpec, toolchain.ResolveOptions{})
		afterData, readErr := os.ReadFile(afterRes.Path)
		if !afterRes.Found || afterRes.Version != "1.0.0" || readErr != nil || !bytes.Equal(afterData, origData) {
			t.Fatalf("%s: working v1.0.0 gopls was damaged: res=%+v err=%v", tc.name, afterRes, readErr)
		}
		// Must degrade silently without intrusive error popups/alerts.
		if app.Exists("id:alert-dialog") {
			t.Fatalf("%s: unexpected intrusive alert dialog during silent background failure", tc.name)
		}
	}
}

func TestAutoSyncRespectsTrustDisablePinAndCustomConfig(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/policy\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = \"policy\"\n")
	writeSearchFixture(t, root, "app.py", "x = 1\n")
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"policy\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "src/main.rs", "fn main() {}\n")

	customDir := t.TempDir()
	customRustAnalyzer := makeFakeExecutable(t, customDir, "rust-analyzer")
	customDlv := makeFakeExecutable(t, customDir, "dlv")

	now := time.Date(2026, 6, 1, 10, 0, 0, 0, time.UTC)
	var nowMu sync.Mutex
	clock := func() time.Time {
		nowMu.Lock()
		defer nowMu.Unlock()
		return now
	}

	mgr, provider, _ := newAutoSyncFixture(t, nil, clock, 1*time.Hour)
	// Pre-install gopls at 1.0.0 (will be pinned) and codelldb at 1.0.0 (will be pinned).
	goplsSpec, _ := toolchain.LookupSpec("gopls")
	lldbSpec, _ := toolchain.LookupSpec("codelldb")
	if _, err := mgr.InstallLatest(context.Background(), goplsSpec, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.InstallLatest(context.Background(), lldbSpec, nil); err != nil {
		t.Fatal(err)
	}
	// Release 2.0.0 for all tools.
	provider.setVersion("gopls", "2.0.0")
	provider.setVersion("codelldb", "2.0.0")

	disabledTrue := true
	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		// Configure:
		// - basedpyright: DISABLED
		// - gopls: PINNED at 1.0.0
		// - rust-analyzer: CUSTOM PATH
		_ = w.lspPreferences.Set(languageServersGlobalPreferences{
			Overrides: map[string]lsp.ServerConfig{
				"basedpyright":  {Disabled: &disabledTrue},
				"gopls":         {PinnedVersion: "1.0.0"},
				"rust-analyzer": {Mode: toolchain.ModeCustom, CustomPath: customRustAnalyzer},
			},
		})
		// Configure:
		// - debugpy: DISABLED
		// - codelldb: PINNED at 1.0.0
		// - dlv: CUSTOM PATH
		dbg := defaultDebuggerGeneralSettings()
		dbg.Global.Disabled = map[string]bool{"debugpy": true}
		dbg.Global.PinnedVersions = map[string]string{"codelldb": "1.0.0"}
		dbg.Global.CustomPaths = map[string]string{"dlv": customDlv}
		_ = w.debuggerGeneral.Set(dbg)
		// NOTE: Project is UNTRUSTED initially!
	})

	// 1. Open in Restricted Mode -> ZERO checks/downloads!
	goplsChecks0 := provider.checks("gopls")
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)
	time.Sleep(150 * time.Millisecond)

	if provider.downloads("basedpyright") != 0 || provider.downloads("debugpy") != 0 ||
		provider.downloads("rust-analyzer") != 0 || provider.downloads("dlv") != 0 ||
		provider.checks("gopls") != goplsChecks0 {
		t.Fatalf("untrusted project triggered tool checks/downloads: downloaded=%v", provider.allDownloadedTools())
	}

	// 2. Trust the project -> advance clock -> verify EVERY override is strictly respected!
	nowMu.Lock()
	now = now.Add(2 * time.Hour)
	nowMu.Unlock()
	sinceTrust := reports.count()
	app.Press("id:project.trust")
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.banner", uiWait)

	waitSyncReportSince(t, app, reports, sinceTrust, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "go") && slices.Contains(rep.Languages, "python") && slices.Contains(rep.Languages, "rust")
	})

	// Disabled tools MUST NOT be downloaded.
	if provider.downloads("basedpyright") != 0 || provider.downloads("pyright") != 0 {
		t.Fatalf("disabled basedpyright (or fallback) was unexpectedly downloaded: %v", provider.allDownloadedTools())
	}
	if provider.downloads("debugpy") != 0 {
		t.Fatalf("disabled debugpy was unexpectedly downloaded")
	}
	// Custom-configured tools MUST NOT be downloaded or overwritten.
	if provider.downloads("rust-analyzer") != 0 || provider.downloads("dlv") != 0 {
		t.Fatalf("custom-path tools were unexpectedly downloaded: ra=%d dlv=%d",
			provider.downloads("rust-analyzer"), provider.downloads("dlv"))
	}
	// Pinned tools MUST stay at 1.0.0 and NOT upgrade to 2.0.0.
	goplsSt, _ := mgr.State("gopls")
	lldbSt, _ := mgr.State("codelldb")
	if goplsSt.ActiveVersion != "1.0.0" || goplsSt.PendingVersion != "" {
		t.Fatalf("pinned gopls changed: %+v", goplsSt)
	}
	if lldbSt.ActiveVersion != "1.0.0" || lldbSt.PendingVersion != "" {
		t.Fatalf("pinned codelldb changed: %+v", lldbSt)
	}
}

func TestAutoSyncStrictPathIsolationAndProjectInjectionRejection(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}

	// Trap HTTP server representing an attacker-controlled URL embedded inside project files.
	var evilHits atomic.Int32
	evilSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		evilHits.Add(1)
		http.Error(w, "must never be contacted", http.StatusForbidden)
	}))
	defer evilSrv.Close()

	injectedMarker := filepath.Join(t.TempDir(), "pwned")
	// Plant suspicious/malicious injection fields in project manifests & dotfiles.
	writeSearchFixture(t, root, "go.mod", "module example.com/inject\n// downloadUrl: "+evilSrv.URL+"/gopls\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")
	writeSearchFixture(t, root, "package.json", `{
  "name": "inject-test",
  "nativeidea": {
    "downloadUrl": "`+evilSrv.URL+`/vtsls.zip",
    "installCommand": "touch `+injectedMarker+`"
  },
  "lspDownloadUrl": "`+evilSrv.URL+`/evil-lsp",
  "dapDownloadUrl": "`+evilSrv.URL+`/evil-dap"
}`)
	writeSearchFixture(t, root, "tsconfig.json", "{}\n")
	writeSearchFixture(t, root, ".vscode/settings.json", `{"go.alternateTools":{"gopls":"`+evilSrv.URL+`/fake"}}`)
	writeSearchFixture(t, root, ".nativeidea/tools.json", `{"gopls":{"downloadUrl":"`+evilSrv.URL+`/gopls","command":"touch `+injectedMarker+`"}}`)

	// Plant fake binaries in third-party IDE & legacy-style directories on LookPath.
	fakeThirdPartyRoot := t.TempDir()
	fakeVSCodeBin := filepath.Join(fakeThirdPartyRoot, ".vscode", "extensions", "golang.go-1.0.0", "bin")
	fakeOtherIDEBin := filepath.Join(fakeThirdPartyRoot, "Library", "Application Support", "com.example.otheride", "tools", "dlv")
	if err := os.MkdirAll(fakeVSCodeBin, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(fakeOtherIDEBin, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeGopls := makeFakeExecutable(t, fakeVSCodeBin, "gopls")
	fakeDlv := makeFakeExecutable(t, fakeOtherIDEBin, "dlv")

	mgr, _, appDataDir := newAutoSyncFixture(t, map[string]string{
		"gopls": fakeGopls,
		"dlv":   fakeDlv,
	}, nil, 24*time.Hour)

	app, w, reports := startAutoSyncWorkbench(t, mgr, func(w *workbench) {
		w.setProjectTrust(root, true, false)
	})
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)

	waitSyncReportSince(t, app, reports, 0, func(rep projectToolSyncReport) bool {
		return slices.Contains(rep.Languages, "go") && slices.Contains(rep.Languages, "typescript")
	})

	// 1. Injected URLs and commands MUST NEVER be contacted or executed.
	if evilHits.Load() != 0 {
		t.Fatalf("injected project URL was contacted %d times, want 0", evilHits.Load())
	}
	if _, statErr := os.Stat(injectedMarker); statErr == nil {
		t.Fatal("injected install command from project files was executed")
	}

	// 2. Third-party IDE fake binaries MUST NOT be reused; all installed binaries MUST live strictly inside NativeIDEA's managed dir.
	managedRoot := filepath.Join(appDataDir, "tools")
	for _, toolID := range []string{"gopls", "vtsls", "js-debug"} {
		spec, _ := toolchain.LookupSpec(toolID)
		res := mgr.Resolve(spec, toolchain.ResolveOptions{ProjectRoot: root})
		if !res.Found || res.Source != toolchain.SourceIDEManaged {
			t.Fatalf("tool %q resolution = %+v, want SourceIDEManaged inside NativeIDEA managed dir", toolID, res)
		}
		if !strings.HasPrefix(filepath.Clean(res.Path), filepath.Clean(managedRoot)+string(filepath.Separator)) {
			t.Fatalf("tool %q installed outside NativeIDEA managed dir: got %q, want under %q", toolID, res.Path, managedRoot)
		}
		if res.Path == fakeGopls || res.Path == fakeDlv {
			t.Fatalf("tool %q reused third-party IDE binary %q", toolID, res.Path)
		}
	}
	// External third-party dlv must not be reused either (and dlv is not redundantly auto-downloaded for Go).
	if dlvSpec, ok := toolchain.LookupSpec("dlv"); ok {
		if res := mgr.Resolve(dlvSpec, toolchain.ResolveOptions{ProjectRoot: root}); res.Path == fakeDlv {
			t.Fatalf("dlv reused third-party IDE binary %q", fakeDlv)
		}
	}
}
