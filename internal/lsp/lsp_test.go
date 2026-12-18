package lsp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
)

// pipePair provides an in-memory bidirectional io.ReadWriteCloser pair for mock LSP servers.
type pipeEnd struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p pipeEnd) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p pipeEnd) Write(b []byte) (int, error) { return p.w.Write(b) }
func (p pipeEnd) Close() error {
	return errors.Join(p.w.Close(), p.r.Close())
}

func newPipePair() (clientEnd, serverEnd io.ReadWriteCloser) {
	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	return pipeEnd{r: s2cR, w: c2sW}, pipeEnd{r: c2sR, w: s2cW}
}

type mockLSPServer struct {
	stream   io.ReadWriteCloser
	writeMu  sync.Mutex
	caps     map[string]any
	onMethod func(s *mockLSPServer, method string, params json.RawMessage, id json.RawMessage) (any, bool)

	mu            sync.Mutex
	methods       []string
	changes       [][]ContentChangeEvent
	cancelledIDs  []int64
	openedURIs    []string
	savedURIs     []string
	closedURIs    []string
	callCountByOp map[string]int
}

func startMockServer(caps map[string]any, onMethod func(s *mockLSPServer, method string, params json.RawMessage, id json.RawMessage) (any, bool)) (io.ReadWriteCloser, *mockLSPServer) {
	cEnd, sEnd := newPipePair()
	srv := &mockLSPServer{
		stream:        sEnd,
		caps:          caps,
		onMethod:      onMethod,
		callCountByOp: make(map[string]int),
	}
	go srv.serve()
	return cEnd, srv
}

func (s *mockLSPServer) send(msg rpcMessage) {
	body, err := json.Marshal(msg)
	if err != nil {
		return
	}
	s.writeMu.Lock()
	defer s.writeMu.Unlock()
	_, _ = io.WriteString(s.stream, fmt.Sprintf("Content-Length: %d\r\n\r\n", len(body)))
	_, _ = s.stream.Write(body)
}

func (s *mockLSPServer) notify(method string, params any) {
	b, _ := json.Marshal(params)
	s.send(rpcMessage{JSONRPC: "2.0", Method: method, Params: b})
}

func (s *mockLSPServer) close() {
	_ = s.stream.Close()
}

func (s *mockLSPServer) callCount(method string) int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.callCountByOp[method]
}

func (s *mockLSPServer) serve() {
	br := bufio.NewReader(s.stream)
	for {
		body, err := readFramedMessage(br)
		if err != nil {
			return
		}
		var msg rpcMessage
		if json.Unmarshal(body, &msg) != nil {
			continue
		}
		s.mu.Lock()
		s.methods = append(s.methods, msg.Method)
		s.callCountByOp[msg.Method]++
		s.mu.Unlock()

		switch msg.Method {
		case "initialize":
			b, _ := json.Marshal(map[string]any{"capabilities": s.caps})
			s.send(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: b})
		case "initialized":
		case "shutdown":
			s.send(rpcMessage{JSONRPC: "2.0", ID: msg.ID, Result: json.RawMessage("null")})
		case "exit":
			_ = s.stream.Close()
			return
		case "$/cancelRequest":
			var p struct {
				ID int64 `json:"id"`
			}
			if json.Unmarshal(msg.Params, &p) == nil {
				s.mu.Lock()
				s.cancelledIDs = append(s.cancelledIDs, p.ID)
				s.mu.Unlock()
			}
		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			if json.Unmarshal(msg.Params, &p) == nil {
				s.mu.Lock()
				s.openedURIs = append(s.openedURIs, p.TextDocument.URI)
				s.mu.Unlock()
			}
		case "textDocument/didChange":
			var p struct {
				ContentChanges []ContentChangeEvent `json:"contentChanges"`
			}
			if json.Unmarshal(msg.Params, &p) == nil {
				s.mu.Lock()
				s.changes = append(s.changes, p.ContentChanges)
				s.mu.Unlock()
			}
		case "textDocument/didSave":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			if json.Unmarshal(msg.Params, &p) == nil {
				s.mu.Lock()
				s.savedURIs = append(s.savedURIs, p.TextDocument.URI)
				s.mu.Unlock()
			}
		case "textDocument/didClose":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			if json.Unmarshal(msg.Params, &p) == nil {
				s.mu.Lock()
				s.closedURIs = append(s.closedURIs, p.TextDocument.URI)
				s.mu.Unlock()
			}
		default:
			if s.onMethod != nil {
				go func(m rpcMessage) {
					res, handled := s.onMethod(s, m.Method, m.Params, m.ID)
					if !handled {
						if len(m.ID) > 0 {
							s.send(rpcMessage{JSONRPC: "2.0", ID: m.ID, Error: &RPCError{Code: CodeMethodNotFound, Message: m.Method}})
						}
						return
					}
					if len(m.ID) > 0 {
						b, _ := json.Marshal(res)
						s.send(rpcMessage{JSONRPC: "2.0", ID: m.ID, Result: b})
					}
				}(msg)
			}
		}
	}
}

func TestPositionEncodingUTF8AndUTF16(t *testing.T) {
	// 😀 is 4 UTF-8 bytes and 2 UTF-16 code units.
	text := "a😀b\n你好x"
	// Offset of 'b' is 1 + 4 = 5.
	posUTF8 := OffsetToPosition(text, 5, EncodingUTF8)
	if posUTF8 != (Position{Line: 0, Character: 5}) {
		t.Fatalf("UTF-8 position of 'b' = %+v, want {0,5}", posUTF8)
	}
	posUTF16 := OffsetToPosition(text, 5, EncodingUTF16)
	if posUTF16 != (Position{Line: 0, Character: 3}) {
		t.Fatalf("UTF-16 position of 'b' = %+v, want {0,3}", posUTF16)
	}
	if off := LineColumnToOffset(text, posUTF16, EncodingUTF16); off != 5 {
		t.Fatalf("LineColumnToOffset UTF-16 = %d, want 5", off)
	}
	if conv := ConvertPosition(text, posUTF8, EncodingUTF8, EncodingUTF16); conv != posUTF16 {
		t.Fatalf("ConvertPosition UTF-8->UTF-16 = %+v, want %+v", conv, posUTF16)
	}
	// Line 1: '你好x' -> 'x' is at UTF-8 col 6, UTF-16 col 2.
	xOff := strings.IndexByte(text, 'x')
	if got := OffsetToPosition(text, xOff, EncodingUTF8); got != (Position{Line: 1, Character: 6}) {
		t.Fatalf("UTF-8 position of 'x' = %+v", got)
	}
	if got := OffsetToPosition(text, xOff, EncodingUTF16); got != (Position{Line: 1, Character: 2}) {
		t.Fatalf("UTF-16 position of 'x' = %+v", got)
	}
}

func TestClientIncrementalSyncCancellationAndStaleGuards(t *testing.T) {
	root := t.TempDir()
	hoverGate := make(chan struct{})
	hoverStarted := make(chan struct{})
	cancelGate := make(chan struct{})

	var receivedDiags []PublishDiagnosticsParams
	var diagsMu sync.Mutex

	stream, srv := startMockServer(map[string]any{
		"positionEncoding": "utf-8",
		"textDocumentSync": map[string]any{"change": SyncIncremental, "save": true},
		"hoverProvider":    true,
		"completionProvider": map[string]any{},
	}, func(_ *mockLSPServer, method string, _ json.RawMessage, _ json.RawMessage) (any, bool) {
		switch method {
		case "textDocument/hover":
			close(hoverStarted)
			<-hoverGate
			return map[string]any{"contents": map[string]any{"kind": "markdown", "value": "stale hover"}}, true
		case "textDocument/completion":
			<-cancelGate
			return nil, true
		}
		return nil, false
	})
	defer srv.close()

	spec := ServerSpec{ID: "mock-py", Name: "MockPy", Languages: []string{"python"}, Role: RolePrimary, Command: "mock-py"}
	client, err := StartClient(context.Background(), root, spec, stream, ClientHooks{
		OnDiagnostics: func(_ string, p PublishDiagnosticsParams) {
			diagsMu.Lock()
			receivedDiags = append(receivedDiags, p)
			diagsMu.Unlock()
		},
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer client.Shutdown(context.Background())

	if client.PositionEncoding() != EncodingUTF8 {
		t.Fatalf("negotiated encoding = %s, want utf-8", client.PositionEncoding())
	}

	// Open, incremental change, save, and verify incremental range.
	if err := client.DidOpen(context.Background(), "main.py", "python", 1, "x = '😀'\n"); err != nil {
		t.Fatalf("DidOpen: %v", err)
	}
	if err := client.DidChange(context.Background(), "main.py", "python", 2, "x = '😀!'\n"); err != nil {
		t.Fatalf("DidChange: %v", err)
	}
	if err := client.DidSave(context.Background(), "main.py", "x = '😀!'\n"); err != nil {
		t.Fatalf("DidSave: %v", err)
	}

	// Wait briefly for server goroutine to record notifications.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		n := len(srv.changes)
		saved := len(srv.savedURIs)
		srv.mu.Unlock()
		if n > 0 && saved > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	srv.mu.Lock()
	if len(srv.changes) != 1 || len(srv.changes[0]) != 1 || srv.changes[0][0].Range == nil {
		srv.mu.Unlock()
		t.Fatalf("expected 1 incremental change with range, got %+v", srv.changes)
	}
	chg := srv.changes[0][0]
	srv.mu.Unlock()
	// Inserted '!' right after '😀' (5 + 4 = UTF-8 col 9).
	if chg.Text != "!" || chg.Range.Start != (Position{Line: 0, Character: 9}) || chg.Range.End != (Position{Line: 0, Character: 9}) {
		t.Fatalf("unexpected incremental change: %+v", chg)
	}

	// Stale diagnostics version (v1 when open doc is v2) must be dropped.
	v1, v2 := 1, 2
	srv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI: client.URI("main.py"), Version: &v1,
		Diagnostics: []Diagnostic{{Message: "old"}},
	})
	srv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI: client.URI("main.py"), Version: &v2,
		Diagnostics: []Diagnostic{{Message: "fresh"}},
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		diagsMu.Lock()
		n := len(receivedDiags)
		diagsMu.Unlock()
		if n > 0 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	diagsMu.Lock()
	if len(receivedDiags) != 1 || len(receivedDiags[0].Diagnostics) != 1 || receivedDiags[0].Diagnostics[0].Message != "fresh" {
		t.Fatalf("unexpected received diagnostics: %+v", receivedDiags)
	}
	diagsMu.Unlock()

	// Stale result guard: start Hover at rev 2, advance doc to rev 3 before response arrives -> ErrStaleResult.
	hoverErrCh := make(chan error, 1)
	go func() {
		_, err := client.Hover(context.Background(), "main.py", 2, Position{Line: 0, Character: 0})
		hoverErrCh <- err
	}()
	<-hoverStarted
	if err := client.DidChange(context.Background(), "main.py", "python", 3, "x = '😀!!'\n"); err != nil {
		t.Fatalf("DidChange rev 3: %v", err)
	}
	close(hoverGate)
	if err := <-hoverErrCh; !errors.Is(err, ErrStaleResult) {
		t.Fatalf("expected ErrStaleResult for superseded hover, got %v", err)
	}

	// Cancellation sends $/cancelRequest to server.
	cancelCtx, cancel := context.WithCancel(context.Background())
	compErrCh := make(chan error, 1)
	go func() {
		_, err := client.Completion(cancelCtx, "main.py", 3, Position{Line: 0, Character: 0})
		compErrCh <- err
	}()
	time.Sleep(20 * time.Millisecond)
	cancel()
	if err := <-compErrCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("expected context.Canceled, got %v", err)
	}
	close(cancelGate)

	deadline = time.Now().Add(2 * time.Second)
	cancelled := false
	for time.Now().Before(deadline) {
		srv.mu.Lock()
		cancelled = len(srv.cancelledIDs) > 0
		srv.mu.Unlock()
		if cancelled {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !cancelled {
		t.Fatal("server never received $/cancelRequest")
	}

	if err := client.DidClose(context.Background(), "main.py"); err != nil {
		t.Fatalf("DidClose: %v", err)
	}
}

func TestSessionTrustGateCrashBackoffAndIdleUnload(t *testing.T) {
	root := t.TempDir()
	trusted := atomic.Bool{}
	trusted.Store(false)

	var starts atomic.Int32
	var srvMu sync.Mutex
	var servers []*mockLSPServer

	opener := func(_ context.Context) (io.ReadWriteCloser, func(), error) {
		starts.Add(1)
		stream, srv := startMockServer(map[string]any{"hoverProvider": true}, nil)
		srvMu.Lock()
		servers = append(servers, srv)
		srvMu.Unlock()
		return stream, srv.close, nil
	}

	spec := ServerSpec{ID: "basedpyright", Name: "basedpyright", Languages: []string{"python"}, Role: RolePrimary, Command: "basedpyright-langserver"}
	session := NewSession(SessionOptions{
		Root:           root,
		Spec:           spec,
		Trusted:        trusted.Load,
		StreamOpener:   opener,
		InitialBackoff: 10 * time.Millisecond,
		MaxBackoff:     30 * time.Millisecond,
		MaxRestarts:    2,
		BackoffWindow:  time.Minute,
		IdleTimeout:    0,
	})
	defer session.Stop(context.Background())

	// 1. Untrusted project refuses to start.
	if _, err := session.EnsureStarted(context.Background()); !errors.Is(err, ErrUntrustedProject) {
		t.Fatalf("untrusted start = %v, want ErrUntrustedProject", err)
	}
	if starts.Load() != 0 {
		t.Fatalf("server launched in untrusted project: starts=%d", starts.Load())
	}

	// 2. Grant trust -> starts cleanly.
	trusted.Store(true)
	session.TrackDocument(OpenDocument{URI: FileURI(filepath.Join(root, "app.py")), LanguageID: "python", Revision: 1, Text: "x = 1\n"})
	if _, err := session.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("trusted start: %v", err)
	}
	if starts.Load() != 1 {
		t.Fatalf("starts = %d, want 1", starts.Load())
	}

	// 3. Simulate crashes beyond MaxRestarts=2 -> auto-restarts twice, third crash enters StateFailed.
	for i := 0; i < 3; i++ {
		deadline := time.Now().Add(2 * time.Second)
		for time.Now().Before(deadline) {
			srvMu.Lock()
			have := len(servers) > i
			srvMu.Unlock()
			if have && session.Client() != nil {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		srvMu.Lock()
		srv := servers[i]
		srvMu.Unlock()
		srv.close()
	}

	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := session.State()
		if st == StateFailed {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st, _ := session.State(); st != StateFailed {
		t.Fatalf("expected StateFailed after exceeding MaxRestarts, got %s (starts=%d)", st, starts.Load())
	}
	if starts.Load() != 3 { // 1 initial + 2 restarts
		t.Fatalf("starts after bounded restarts = %d, want 3", starts.Load())
	}

	// 4. Manual Restart clears backoff and brings server back to StateRunning.
	if _, err := session.Restart(context.Background()); err != nil {
		t.Fatalf("manual Restart: %v", err)
	}
	if st, _ := session.State(); st != StateRunning {
		t.Fatalf("state after manual Restart = %s, want running", st)
	}

	// 5. RevokeTrust stops running session immediately.
	trusted.Store(false)
	session.RevokeTrust()
	if st, _ := session.State(); st != StateStopped {
		t.Fatalf("state after RevokeTrust = %s, want stopped", st)
	}

	// 6. Configurable idle unload.
	trusted.Store(true)
	idleSession := NewSession(SessionOptions{
		Root:         root,
		Spec:         spec,
		Trusted:      trusted.Load,
		StreamOpener: opener,
		IdleTimeout:  60 * time.Millisecond,
	})
	defer idleSession.Stop(context.Background())

	if _, err := idleSession.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("idle session start: %v", err)
	}
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		st, _ := idleSession.State()
		if st == StateIdle {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if st, _ := idleSession.State(); st != StateIdle {
		t.Fatalf("expected StateIdle after IdleTimeout, got %s", st)
	}
	// Transparent wake-up on next EnsureStarted.
	if _, err := idleSession.EnsureStarted(context.Background()); err != nil {
		t.Fatalf("wake-up after idle: %v", err)
	}
	if st, _ := idleSession.State(); st != StateRunning {
		t.Fatalf("state after idle wake-up = %s, want running", st)
	}
}

func TestMultiLSPSelectionPrimaryMutualExclusionMarkersAndCustom(t *testing.T) {
	catalog := DefaultCatalog()
	resolved := map[string]toolchain.Resolution{
		"basedpyright": {Found: true, Path: "/usr/local/bin/basedpyright-langserver", Source: toolchain.SourceSystemPATH, Reason: "Found on PATH"},
		"ruff":         {Found: true, Path: "/proj/.venv/bin/ruff", Source: toolchain.SourceProjectEnv, Reason: "Detected in .venv/bin"},
		"vtsls":        {Found: true, Path: "/usr/local/bin/vtsls", Source: toolchain.SourceSystemPATH, Reason: "Found on PATH"},
		"deno":         {Found: true, Path: "/usr/local/bin/deno", Source: toolchain.SourceSystemPATH, Reason: "Found on PATH"},
		"biome":        {Found: true, Path: "/proj/node_modules/.bin/biome", Source: toolchain.SourceProjectEnv, Reason: "Detected in node_modules/.bin"},
	}
	resolver := func(spec ServerSpec, _ toolchain.ResolveOptions) toolchain.Resolution {
		return resolved[spec.ID]
	}

	// 1. Python with pyproject.toml [tool.ruff] -> basedpyright primary + ruff auxiliary.
	pyRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(pyRoot, "pyproject.toml"), []byte("[project]\nname='demo'\n[tool.ruff]\nline-length = 100\n"), 0o600)
	pyPlan := SelectServers(SelectionRequest{
		LanguageID:  "python",
		FilePath:    "app.py",
		ProjectRoot: pyRoot,
		Catalog:     catalog,
		Resolver:    resolver,
	})
	if pyPlan.Primary == nil || pyPlan.Primary.Spec.ID != "basedpyright" || !pyPlan.Primary.Active {
		t.Fatalf("Python primary = %+v", pyPlan.Primary)
	}
	if len(pyPlan.Auxiliaries) != 1 || pyPlan.Auxiliaries[0].Spec.ID != "ruff" || !pyPlan.Auxiliaries[0].Active || !strings.Contains(pyPlan.Auxiliaries[0].Reason, "[tool.ruff]") {
		t.Fatalf("Python auxiliaries = %+v", pyPlan.Auxiliaries)
	}

	// 2. TypeScript with deno.json + biome.json -> deno wins over vtsls (mutually exclusive!), biome auxiliary active.
	tsRoot := t.TempDir()
	_ = os.WriteFile(filepath.Join(tsRoot, "deno.json"), []byte(`{}`), 0o600)
	_ = os.WriteFile(filepath.Join(tsRoot, "biome.json"), []byte(`{}`), 0o600)
	tsPlan := SelectServers(SelectionRequest{
		LanguageID:  "typescript",
		FilePath:    "index.ts",
		ProjectRoot: tsRoot,
		Catalog:     catalog,
		Resolver:    resolver,
	})
	if tsPlan.Primary == nil || tsPlan.Primary.Spec.ID != "deno" || tsPlan.Primary.Reason != "Matched deno.json" {
		t.Fatalf("Deno marker selection = %+v", tsPlan.Primary)
	}
	activePrimaries := 0
	for _, c := range tsPlan.Candidates {
		if c.Spec.Role == RolePrimary && c.Active {
			activePrimaries++
		}
	}
	if activePrimaries != 1 {
		t.Fatalf("expected exactly 1 active primary, got %d", activePrimaries)
	}
	var activeAux []SelectionEntry
	for _, aux := range tsPlan.Auxiliaries {
		if aux.Active {
			activeAux = append(activeAux, aux)
		}
	}
	if len(activeAux) != 1 || activeAux[0].Spec.ID != "biome" || activeAux[0].Reason != "Matched biome.json" {
		t.Fatalf("Biome auxiliary = %+v (all auxiliaries=%+v)", activeAux, tsPlan.Auxiliaries)
	}

	// 3. Project override beats deno.json marker.
	overridePlan := SelectServers(SelectionRequest{
		LanguageID:     "typescript",
		FilePath:       "index.ts",
		ProjectRoot:    tsRoot,
		Catalog:        catalog,
		ProjectPrimary: map[string]string{"typescript": "vtsls"},
		Resolver:       resolver,
	})
	if overridePlan.Primary == nil || overridePlan.Primary.Spec.ID != "vtsls" || overridePlan.Primary.Reason != "Project override" {
		t.Fatalf("Project override selection = %+v", overridePlan.Primary)
	}

	// 4. Global preference works when no marker overrides.
	plainTSRoot := t.TempDir()
	globalPlan := SelectServers(SelectionRequest{
		LanguageID:    "typescript",
		FilePath:      "index.ts",
		ProjectRoot:   plainTSRoot,
		Catalog:       catalog,
		GlobalPrimary: map[string]string{"typescript": "deno"},
		Resolver:      resolver,
	})
	if globalPlan.Primary == nil || globalPlan.Primary.Spec.ID != "deno" || globalPlan.Primary.Reason != "Global preference" {
		t.Fatalf("Global preference selection = %+v", globalPlan.Primary)
	}

	// 5. Custom ServerSpec validation & selection.
	custom := ServerSpec{
		ID:        "custom-py",
		Name:      "My Custom Py LSP",
		Languages: []string{"python"},
		Role:      RolePrimary,
		Command:   "/opt/my-py-lsp",
		Args:      []string{"--stdio"},
		Priority:  200,
		Custom:    true,
	}
	if err := custom.Validate(); err != nil {
		t.Fatalf("custom spec validation: %v", err)
	}
	customPlan := SelectServers(SelectionRequest{
		LanguageID:  "python",
		FilePath:    "app.py",
		ProjectRoot: t.TempDir(),
		Catalog:     append(catalog, custom),
		Resolver: func(spec ServerSpec, _ toolchain.ResolveOptions) toolchain.Resolution {
			if spec.ID == "custom-py" {
				return toolchain.Resolution{Found: true, Path: "/opt/my-py-lsp", Source: toolchain.SourceCustom, Reason: "Custom path"}
			}
			return resolved[spec.ID]
		},
	})
	if customPlan.Primary == nil || customPlan.Primary.Spec.ID != "custom-py" {
		t.Fatalf("custom server selection = %+v", customPlan.Primary)
	}
}

func TestRouterThreeModeCapabilityRoutingAndDiagnosticsIsolation(t *testing.T) {
	root := t.TempDir()
	uri := FileURI(filepath.Join(root, "app.py"))

	var primaryEmptyDef atomic.Bool

	primaryCaps := map[string]any{
		"textDocumentSync":           SyncFull,
		"completionProvider":         map[string]any{},
		"hoverProvider":              true,
		"codeActionProvider":         true,
		"documentFormattingProvider": true,
		"renameProvider":             map[string]any{"prepareProvider": true},
		"definitionProvider":         true,
	}
	auxCaps := map[string]any{
		"textDocumentSync":           SyncFull,
		"completionProvider":         map[string]any{},
		"hoverProvider":              true,
		"codeActionProvider":         true,
		"documentFormattingProvider": true,
		"definitionProvider":         true,
	}

	pStream, pSrv := startMockServer(primaryCaps, func(_ *mockLSPServer, method string, _ json.RawMessage, _ json.RawMessage) (any, bool) {
		switch method {
		case "textDocument/completion":
			return []CompletionItem{{Label: "from_primary"}}, true
		case "textDocument/hover":
			return map[string]any{"contents": map[string]any{"kind": "markdown", "value": "primary docs"}}, true
		case "textDocument/codeAction":
			return []CodeAction{{Title: "primary fix"}}, true
		case "textDocument/formatting":
			return []TextEdit{{NewText: "primary-formatted"}}, true
		case "textDocument/rename":
			return WorkspaceEdit{Changes: map[string][]TextEdit{uri: {{NewText: "renamed"}}}}, true
		case "textDocument/definition":
			if primaryEmptyDef.Load() {
				return []Location{}, true
			}
			return []Location{{URI: uri, Range: Range{Start: Position{Line: 1, Character: 0}}}}, true
		}
		return nil, false
	})
	defer pSrv.close()

	aStream, aSrv := startMockServer(auxCaps, func(_ *mockLSPServer, method string, _ json.RawMessage, _ json.RawMessage) (any, bool) {
		switch method {
		case "textDocument/completion":
			return []CompletionItem{{Label: "from_ruff"}}, true
		case "textDocument/hover":
			return map[string]any{"contents": map[string]any{"kind": "markdown", "value": "ruff rule info"}}, true
		case "textDocument/codeAction":
			return []CodeAction{{Title: "ruff quickfix"}}, true
		case "textDocument/formatting":
			return []TextEdit{{NewText: "ruff-formatted"}}, true
		case "textDocument/definition":
			return []Location{{URI: uri, Range: Range{Start: Position{Line: 9, Character: 0}}}}, true
		}
		return nil, false
	})
	defer aSrv.close()

	var latestMu sync.Mutex
	var latestDiags []Diagnostic
	router := NewRouter(func(_ string, merged []Diagnostic) {
		latestMu.Lock()
		latestDiags = merged
		latestMu.Unlock()
	})

	primarySpec := ServerSpec{
		ID: "basedpyright", Name: "basedpyright", Languages: []string{"python"}, Role: RolePrimary, Priority: 100,
	}
	auxSpec := ServerSpec{
		ID: "ruff", Name: "Ruff", Languages: []string{"python"}, Role: RoleAuxiliary, Priority: 110,
	}

	pSession := NewSession(SessionOptions{
		Root: root, Spec: primarySpec,
		StreamOpener: func(context.Context) (io.ReadWriteCloser, func(), error) { return pStream, pSrv.close, nil },
		Hooks:        ClientHooks{OnDiagnostics: router.PublishDiagnostics},
	})
	aSession := NewSession(SessionOptions{
		Root: root, Spec: auxSpec,
		StreamOpener: func(context.Context) (io.ReadWriteCloser, func(), error) { return aStream, aSrv.close, nil },
		Hooks:        ClientHooks{OnDiagnostics: router.PublishDiagnostics},
	})
	router.AddSession(pSession)
	router.AddSession(aSession)
	defer router.StopAll(context.Background())

	if err := router.DidOpen(context.Background(), uri, "python", 1, "import os\nx = 1\n"); err != nil {
		t.Fatalf("router DidOpen: %v", err)
	}

	// --- Mode 1: Fan-out & Merge ---
	// 1a. Diagnostics published independently by both servers must merge without clobbering.
	pSrv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI: uri, Diagnostics: []Diagnostic{{Message: "type mismatch", Source: "basedpyright"}},
	})
	aSrv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI: uri, Diagnostics: []Diagnostic{{Message: "unused import os", Source: "Ruff"}},
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if len(router.DiagnosticsForURI(uri)) == 2 {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	diags := router.DiagnosticsForURI(uri)
	if len(diags) != 2 {
		t.Fatalf("merged diagnostics count = %d, want 2: %+v", len(diags), diags)
	}
	// Updating only ruff diagnostics must keep basedpyright's diagnostic intact.
	aSrv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI: uri, Diagnostics: []Diagnostic{{Message: "ruff updated", Source: "Ruff"}},
	})
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		cur := router.DiagnosticsForURI(uri)
		if len(cur) == 2 && (cur[0].Message == "ruff updated" || cur[1].Message == "ruff updated") {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	diags = router.DiagnosticsForURI(uri)
	seenPrimary, seenRuff := false, false
	for _, d := range diags {
		if d.ServerID == "basedpyright" && d.Source == "basedpyright" && d.Message == "type mismatch" {
			seenPrimary = true
		}
		if d.ServerID == "ruff" && d.Source == "Ruff" && d.Message == "ruff updated" {
			seenRuff = true
		}
	}
	if !seenPrimary || !seenRuff {
		t.Fatalf("diagnostics clobbered or lost ServerID/Source: %+v", diags)
	}
	latestMu.Lock()
	cbCount := len(latestDiags)
	latestMu.Unlock()
	if cbCount != 2 {
		t.Fatalf("onDiagnostics callback received %d items, want 2", cbCount)
	}

	// 1b. Completion, Hover, CodeAction fan-out & merge.
	items, err := router.Completion(context.Background(), uri, "python", 1, Position{})
	if err != nil || len(items) != 2 {
		t.Fatalf("merged completion = %+v, err=%v", items, err)
	}
	hover, err := router.Hover(context.Background(), uri, "python", 1, Position{})
	if err != nil || hover == nil || !strings.Contains(hover.Contents.Value, "primary docs") || !strings.Contains(hover.Contents.Value, "ruff rule info") {
		t.Fatalf("merged hover = %+v, err=%v", hover, err)
	}
	actions, err := router.CodeAction(context.Background(), uri, "python", 1, Range{}, diags)
	if err != nil || len(actions) != 2 {
		t.Fatalf("merged codeActions = %+v, err=%v", actions, err)
	}

	// --- Mode 2: Single Winner ---
	// Ruff has higher priority (110 > 100) for formatting -> ONLY ruff is called!
	edits, winnerID, err := router.Formatting(context.Background(), uri, "python", 1, FormattingOptions{TabSize: 4, InsertSpaces: true})
	if err != nil || winnerID != "ruff" || len(edits) != 1 || edits[0].NewText != "ruff-formatted" {
		t.Fatalf("single-winner formatting = winner:%s edits:%+v err:%v", winnerID, edits, err)
	}
	if pSrv.callCount("textDocument/formatting") != 0 || aSrv.callCount("textDocument/formatting") != 1 {
		t.Fatalf("formatting invoked wrong servers: primary=%d aux=%d", pSrv.callCount("textDocument/formatting"), aSrv.callCount("textDocument/formatting"))
	}
	// Only basedpyright advertises rename -> ONLY basedpyright is called!
	wsEdit, renameWinner, err := router.Rename(context.Background(), uri, "python", 1, Position{}, "new_name")
	if err != nil || renameWinner != "basedpyright" || wsEdit == nil {
		t.Fatalf("single-winner rename = winner:%s edit:%+v err:%v", renameWinner, wsEdit, err)
	}

	// --- Mode 3: Ordered Fallback ---
	// 3a. Primary returns a definition -> auxiliary is NOT called.
	locs, defServer, err := router.Definition(context.Background(), uri, "python", 1, Position{})
	if err != nil || defServer != "basedpyright" || len(locs) != 1 || locs[0].Range.Start.Line != 1 {
		t.Fatalf("ordered fallback primary hit = server:%s locs:%+v err:%v", defServer, locs, err)
	}
	if aSrv.callCount("textDocument/definition") != 0 {
		t.Fatalf("auxiliary definition should not be called when primary returned results")
	}
	// 3b. Primary returns empty -> router falls back to auxiliary!
	primaryEmptyDef.Store(true)
	locs, defServer, err = router.Definition(context.Background(), uri, "python", 1, Position{})
	if err != nil || defServer != "ruff" || len(locs) != 1 || locs[0].Range.Start.Line != 9 {
		t.Fatalf("ordered fallback aux hit = server:%s locs:%+v err:%v", defServer, locs, err)
	}
}

func TestClientCallerEncodingUTF16BridgeAndConfiguration(t *testing.T) {
	root := t.TempDir()
	// Line 0: "😀 = foo" -> '😀' is 4 UTF-8 bytes (2 UTF-16 code units).
	// "foo" starts at UTF-8 col 7, UTF-16 col 5, and ends at UTF-8 col 10, UTF-16 col 8.
	docText := "😀 = foo\n"
	var gotHoverUTF8Col int
	var gotDidChangeCfg map[string]any
	var gotConfigResponse []any
	var mu sync.Mutex

	stream, srv := startMockServer(map[string]any{
		"positionEncoding":   "utf-8",
		"textDocumentSync":   map[string]any{"change": SyncIncremental, "save": true},
		"hoverProvider":      true,
		"completionProvider": map[string]any{},
		"renameProvider":     true,
		"inlayHintProvider":  true,
	}, func(_ *mockLSPServer, method string, params json.RawMessage, _ json.RawMessage) (any, bool) {
		switch method {
		case "workspace/didChangeConfiguration":
			var p struct {
				Settings map[string]any `json:"settings"`
			}
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			gotDidChangeCfg = p.Settings
			mu.Unlock()
			return nil, false
		case "textDocument/hover":
			var p struct {
				Position Position `json:"position"`
			}
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			gotHoverUTF8Col = p.Position.Character
			mu.Unlock()
			return map[string]any{
				"contents": map[string]any{"kind": "markdown", "value": "foo: int"},
				"range":    Range{Start: Position{Line: 0, Character: 7}, End: Position{Line: 0, Character: 10}},
			}, true
		case "textDocument/completion":
			return []CompletionItem{{
				Label: "foobar",
				TextEdit: &TextEdit{
					Range:   Range{Start: Position{Line: 0, Character: 7}, End: Position{Line: 0, Character: 10}},
					NewText: "foobar",
				},
			}}, true
		case "textDocument/inlayHint":
			return []InlayHint{{
				Position: Position{Line: 0, Character: 10},
				Label:    json.RawMessage(`": int"`),
				Kind:     1,
			}}, true
		case "textDocument/rename":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				NewName string `json:"newName"`
			}
			_ = json.Unmarshal(params, &p)
			return WorkspaceEdit{
				DocumentChanges: []TextDocumentEdit{{
					TextDocument: VersionedTextDocumentIdentifier{URI: p.TextDocument.URI},
					Edits: []TextEdit{{
						Range:   Range{Start: Position{Line: 0, Character: 7}, End: Position{Line: 0, Character: 10}},
						NewText: p.NewName,
					}},
				}},
			}, true
		}
		return nil, false
	})
	defer srv.close()

	var diagRanges []Range
	diagCh := make(chan struct{}, 1)
	spec := ServerSpec{ID: "mock-utf8", Name: "MockUTF8", Languages: []string{"python"}, Role: RolePrimary}
	client, err := StartClient(context.Background(), root, spec, stream, ClientHooks{
		CallerEncoding: EncodingUTF16,
		OnDiagnostics: func(_ string, p PublishDiagnosticsParams) {
			mu.Lock()
			for _, d := range p.Diagnostics {
				diagRanges = append(diagRanges, d.Range)
			}
			mu.Unlock()
			select {
			case diagCh <- struct{}{}:
			default:
			}
		},
		OnConfiguration: func(_ string, section string) any {
			if section == "python" {
				return map[string]any{"pythonPath": "/venv/bin/python"}
			}
			return map[string]any{}
		},
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer client.Shutdown(context.Background())

	uri := client.URI("app.py")
	if err := client.DidOpen(context.Background(), uri, "python", 1, docText); err != nil {
		t.Fatalf("DidOpen: %v", err)
	}
	if err := client.DidChangeConfiguration(context.Background(), map[string]any{"python": map[string]any{"pythonPath": "/venv/bin/python"}}); err != nil {
		t.Fatalf("DidChangeConfiguration: %v", err)
	}

	// Hover at UTF-16 col 5 -> server must receive UTF-8 col 7, and response range converts back to UTF-16 [5, 8).
	h, err := client.Hover(context.Background(), uri, 1, Position{Line: 0, Character: 5})
	if err != nil || h == nil || h.Range == nil {
		t.Fatalf("Hover = %+v, err=%v", h, err)
	}
	mu.Lock()
	wireCol := gotHoverUTF8Col
	mu.Unlock()
	if wireCol != 7 {
		t.Fatalf("server received UTF-8 col %d, want 7", wireCol)
	}
	if h.Range.Start.Character != 5 || h.Range.End.Character != 8 {
		t.Fatalf("hover range converted to UTF-16 = %+v, want [5, 8)", *h.Range)
	}

	// Completion TextEdit range converts UTF-8 [7, 10) -> UTF-16 [5, 8).
	items, err := client.Completion(context.Background(), uri, 1, Position{Line: 0, Character: 5})
	if err != nil || len(items) != 1 || items[0].TextEdit == nil || items[0].TextEdit.Range.Start.Character != 5 || items[0].TextEdit.Range.End.Character != 8 {
		t.Fatalf("Completion = %+v, err=%v", items, err)
	}

	// InlayHint position converts UTF-8 col 10 -> UTF-16 col 8, and LabelText decodes cleanly.
	hints, err := client.InlayHints(context.Background(), uri, 1, Range{Start: Position{Line: 0}, End: Position{Line: 1}})
	if err != nil || len(hints) != 1 || hints[0].Position.Character != 8 || hints[0].LabelText() != ": int" {
		t.Fatalf("InlayHints = %+v, err=%v", hints, err)
	}

	// Rename DocumentChanges converts UTF-8 [7, 10) -> UTF-16 [5, 8) and merges via AllChanges().
	wsEdit, err := client.Rename(context.Background(), uri, 1, Position{Line: 0, Character: 5}, "bar")
	if err != nil || wsEdit == nil {
		t.Fatalf("Rename = %+v, err=%v", wsEdit, err)
	}
	allChanges := wsEdit.AllChanges()
	if len(allChanges[uri]) != 1 || allChanges[uri][0].Range.Start.Character != 5 || allChanges[uri][0].Range.End.Character != 8 {
		t.Fatalf("Rename AllChanges = %+v", allChanges)
	}

	// Diagnostic published in UTF-8 [7, 10) converts to UTF-16 [5, 8).
	srv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI: uri,
		Diagnostics: []Diagnostic{{
			Range:   Range{Start: Position{Line: 0, Character: 7}, End: Position{Line: 0, Character: 10}},
			Message: "unicode diag",
		}},
	})
	select {
	case <-diagCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for diagnostic")
	}
	mu.Lock()
	if len(diagRanges) != 1 || diagRanges[0].Start.Character != 5 || diagRanges[0].End.Character != 8 {
		t.Fatalf("diagnostic UTF-16 range = %+v, want [5, 8)", diagRanges)
	}
	if gotDidChangeCfg == nil {
		t.Fatalf("expected didChangeConfiguration to reach server")
	}
	mu.Unlock()
	_ = gotConfigResponse
}

func TestClientDefinitionSupportsLocationLinkAndEncodedURI(t *testing.T) {
	root := t.TempDir()
	extDir := filepath.Join(t.TempDir(), "site packages", "demo lib")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	targetFile := filepath.Join(extDir, "stub.pyi")
	targetURI := FileURI(targetFile)

	var mode atomic.Int32
	stream, srv := startMockServer(map[string]any{
		"positionEncoding":   "utf-16",
		"textDocumentSync":   SyncFull,
		"definitionProvider": true,
	}, func(_ *mockLSPServer, method string, _ json.RawMessage, _ json.RawMessage) (any, bool) {
		if method != "textDocument/definition" {
			return nil, false
		}
		switch mode.Load() {
		case 0:
			// []LocationLink with targetSelectionRange
			return []map[string]any{{
				"targetUri":            targetURI,
				"targetRange":          Range{Start: Position{Line: 10, Character: 0}, End: Position{Line: 14, Character: 0}},
				"targetSelectionRange": Range{Start: Position{Line: 10, Character: 4}, End: Position{Line: 10, Character: 12}},
			}}, true
		case 1:
			// []LocationLink falling back to targetRange when targetSelectionRange is absent
			return []map[string]any{{
				"targetUri":   targetURI,
				"targetRange": Range{Start: Position{Line: 22, Character: 4}, End: Position{Line: 22, Character: 16}},
			}}, true
		case 2:
			// Single LocationLink object
			return map[string]any{
				"targetUri":            targetURI,
				"targetSelectionRange": Range{Start: Position{Line: 3, Character: 8}, End: Position{Line: 3, Character: 15}},
			}, true
		default:
			// Single Location object
			return Location{URI: targetURI, Range: Range{Start: Position{Line: 7, Character: 2}, End: Position{Line: 7, Character: 9}}}, true
		}
	})
	defer srv.close()

	spec := ServerSpec{ID: "mock-def", Name: "MockDef", Languages: []string{"python"}, Role: RolePrimary}
	client, err := StartClient(context.Background(), root, spec, stream, ClientHooks{CallerEncoding: EncodingUTF16})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer client.Close()

	uri := FileURI(filepath.Join(root, "app.py"))
	if err := client.DidOpen(context.Background(), uri, "python", 1, "import stub\nstub.run()\n"); err != nil {
		t.Fatalf("DidOpen: %v", err)
	}

	checks := []struct {
		mode int32
		line int
		char int
	}{
		{0, 10, 4},
		{1, 22, 4},
		{2, 3, 8},
		{3, 7, 2},
	}
	for _, tc := range checks {
		mode.Store(tc.mode)
		locs, err := client.Definition(context.Background(), uri, 1, Position{Line: 1, Character: 6})
		if err != nil {
			t.Fatalf("mode %d Definition err: %v", tc.mode, err)
		}
		if len(locs) != 1 {
			t.Fatalf("mode %d Definition len = %d, want 1 (%+v)", tc.mode, len(locs), locs)
		}
		gotPath, ok := LocalPathFromURI(locs[0].URI)
		if !ok || gotPath != filepath.Clean(targetFile) {
			t.Fatalf("mode %d URI %q -> local %q (ok=%v), want %q", tc.mode, locs[0].URI, gotPath, ok, targetFile)
		}
		if locs[0].Range.Start.Line != tc.line || locs[0].Range.Start.Character != tc.char {
			t.Fatalf("mode %d range start = %+v, want %d:%d", tc.mode, locs[0].Range.Start, tc.line, tc.char)
		}
	}
}
