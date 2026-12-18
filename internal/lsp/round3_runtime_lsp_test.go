package lsp

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"
)

func TestRound3ComputeIncrementalChangeAppendAndCJK(t *testing.T) {
	cases := []struct {
		name    string
		oldText string
		newText string
	}{
		{name: "append ascii at EOF", oldText: "a", newText: "ab"},
		{name: "append ascii multiline", oldText: "line1\nline2", newText: "line1\nline2\nline3"},
		{name: "append chinese at EOF", oldText: "你好", newText: "你好的"},
		{name: "append emoji at EOF", oldText: "😀", newText: "😀🚀"},
		{name: "delete chinese at EOF", oldText: "你好世界", newText: "你好"},
		{name: "replace emoji sharing prefix bytes", oldText: "a😀b", newText: "a😁b"},
		{name: "replace chinese sharing suffix bytes", oldText: "你", newText: "😠"},
		{name: "insert middle on CJK emoji line", oldText: "// 中文😀 foo()", newText: "// 中文😀 bar_foo()"},
		{name: "replace empty with emoji", oldText: "", newText: "🚀测试"},
		{name: "delete all", oldText: "🚀测试", newText: ""},
	}
	for _, enc := range []PositionEncoding{EncodingUTF8, EncodingUTF16} {
		for _, tc := range cases {
			t.Run(string(enc)+"/"+tc.name, func(t *testing.T) {
				ev := ComputeIncrementalChange(tc.oldText, tc.newText, enc)
				if ev.Range == nil {
					t.Fatalf("expected non-nil incremental range")
				}
				got, err := ApplyTextEdits(tc.oldText, []TextEdit{{Range: *ev.Range, NewText: ev.Text}}, enc)
				if err != nil {
					t.Fatalf("ApplyTextEdits failed: %v", err)
				}
				if got != tc.newText {
					t.Fatalf("round-trip mismatch: got %q, want %q (range=%+v, text=%q)", got, tc.newText, *ev.Range, ev.Text)
				}
			})
		}
	}
}

func TestRound3UTF16ClientWithUTF8ServerCJKEmojiAllEndpoints(t *testing.T) {
	// Line 0: "// 中文😀 var greeting = 1\n"
	// Prefix before "greeting": "// 中文😀 var "
	// UTF-8 bytes: 3 ("// ") + 6 ("中文") + 4 ("😀") + 5 (" var ") = 18 bytes.
	// UTF-16 units: 3 ("// ") + 2 ("中文") + 2 ("😀") + 5 (" var ") = 12 code units.
	// "greeting" is 8 ASCII bytes and 8 UTF-16 code units:
	//   UTF-8 range: [18, 26)
	//   UTF-16 range: [12, 20)
	docText := "// 中文😀 var greeting = 1\n// 🚀第二行 func run() {}\n"
	root := t.TempDir()
	uri := FileURI(filepath.Join(root, "sample.py"))

	var (
		mu              sync.Mutex
		sawHoverPos     Position
		sawDefPos       Position
		sawRefPos       Position
		sawCompPos      Position
		sawRenamePos    Position
		sawCodeActRange Range
	)

	caps := map[string]any{
		"positionEncoding":                "utf-8",
		"textDocumentSync":                SyncIncremental,
		"hoverProvider":                   true,
		"definitionProvider":              true,
		"referencesProvider":              true,
		"completionProvider":              true,
		"renameProvider":                  map[string]any{"prepareProvider": true},
		"inlayHintProvider":               true,
		"semanticTokensProvider":          true,
		"documentSymbolProvider":          true,
		"colorProvider":                   true,
		"foldingRangeProvider":            true,
		"codeActionProvider":              true,
		"documentFormattingProvider":      true,
		"documentRangeFormattingProvider": true,
	}

	cEnd, srv := startMockServer(caps, func(s *mockLSPServer, method string, params json.RawMessage, _ json.RawMessage) (any, bool) {
		switch method {
		case "textDocument/hover":
			var p struct{ Position Position `json:"position"` }
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			sawHoverPos = p.Position
			mu.Unlock()
			return map[string]any{
				"contents": MarkupContent{Kind: "markdown", Value: "var greeting: int"},
				"range":    Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}},
			}, true
		case "textDocument/definition":
			var p struct{ Position Position `json:"position"` }
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			sawDefPos = p.Position
			mu.Unlock()
			return []Location{{
				URI:   uri,
				Range: Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}},
			}}, true
		case "textDocument/references":
			var p struct{ Position Position `json:"position"` }
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			sawRefPos = p.Position
			mu.Unlock()
			return []Location{{
				URI:   uri,
				Range: Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}},
			}}, true
		case "textDocument/completion":
			var p struct{ Position Position `json:"position"` }
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			sawCompPos = p.Position
			mu.Unlock()
			return []CompletionItem{{
				Label:    "greeting",
				TextEdit: &TextEdit{Range: Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}}, NewText: "greeting"},
				AdditionalTextEdits: []TextEdit{{
					Range:   Range{Start: Position{Line: 1, Character: 17}, End: Position{Line: 1, Character: 21}},
					NewText: "func",
				}},
			}}, true
		case "textDocument/prepareRename":
			// Return bare Range (valid LSP 3.17 variant!) in UTF-8 bytes.
			return Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}}, true
		case "textDocument/rename":
			var p struct{ Position Position `json:"position"` }
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			sawRenamePos = p.Position
			mu.Unlock()
			return WorkspaceEdit{
				Changes: map[string][]TextEdit{
					uri: {{Range: Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}}, NewText: "salutation"}},
				},
			}, true
		case "textDocument/inlayHint":
			return []InlayHint{{
				Position: Position{Line: 0, Character: 26},
				Label:    json.RawMessage(`": int"`),
				Kind:     1,
			}}, true
		case "textDocument/semanticTokens/full":
			// Line 0 tokens (UTF-8):
			//  1. "// 中文😀" at byte 0, byte len 13 (UTF-16 col 0, len 7)
			//  2. "greeting" at byte 18 (delta 18), byte len 8 (UTF-16 col 12, delta 12, len 8)
			// Line 1 token (UTF-8):
			//  3. "run" in "// 🚀第二行 func run() {}"
			//     UTF-8 prefix "// 🚀第二行 func ": 3 + 4 + 9 + 6 = 22 bytes (UTF-16: 3 + 2 + 3 + 6 = 14)
			return SemanticTokens{
				Data: []uint32{
					0, 0, 13, 1, 0,
					0, 18, 8, 2, 0,
					1, 22, 3, 3, 0,
				},
			}, true
		case "textDocument/documentSymbol":
			return []DocumentSymbol{{
				Name:           "greeting",
				Kind:           13,
				Range:          Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}},
				SelectionRange: Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}},
				Children: []DocumentSymbol{{
					Name:           "run",
					Kind:           12,
					Range:          Range{Start: Position{Line: 1, Character: 22}, End: Position{Line: 1, Character: 25}},
					SelectionRange: Range{Start: Position{Line: 1, Character: 22}, End: Position{Line: 1, Character: 25}},
				}},
			}}, true
		case "textDocument/documentColor":
			return []ColorInformation{{
				Range: Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}},
				Color: Color{Red: 1, Alpha: 1},
			}}, true
		case "textDocument/foldingRange":
			sc, ec := 18, 26
			return []FoldingRange{{
				StartLine:      0,
				StartCharacter: &sc,
				EndLine:        0,
				EndCharacter:   &ec,
			}}, true
		case "textDocument/codeAction":
			var p struct{ Range Range `json:"range"` }
			_ = json.Unmarshal(params, &p)
			mu.Lock()
			sawCodeActRange = p.Range
			mu.Unlock()
			return []CodeAction{{
				Title: "Rename greeting",
				Kind:  "quickfix",
				Diagnostics: []Diagnostic{{
					Range:   Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}},
					Message: "unused",
				}},
				Edit: &WorkspaceEdit{
					Changes: map[string][]TextEdit{
						uri: {{Range: Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}}, NewText: "_greeting"}},
					},
				},
			}}, true
		}
		return nil, false
	})
	defer srv.close()

	diagCh := make(chan PublishDiagnosticsParams, 16)
	client, err := StartClient(context.Background(), root, ServerSpec{ID: "mock-utf8", Name: "MockUTF8"}, cEnd, ClientHooks{
		CallerEncoding: EncodingUTF16,
		OnDiagnostics: func(_ string, p PublishDiagnosticsParams) {
			diagCh <- p
		},
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer func() { _ = client.Shutdown(context.Background()) }()

	if client.PositionEncoding() != EncodingUTF8 {
		t.Fatalf("negotiated encoding = %q, want utf-8", client.PositionEncoding())
	}

	ctx := context.Background()
	// Open once, then call DidOpen again with same rev/text -> MUST NOT send duplicate didOpen.
	if err := client.DidOpen(ctx, uri, "python", 1, docText); err != nil {
		t.Fatalf("DidOpen 1: %v", err)
	}
	if err := client.DidOpen(ctx, uri, "python", 1, docText); err != nil {
		t.Fatalf("DidOpen 2 (idempotent): %v", err)
	}
	// Incremental append at EOF must succeed without panicking and convert to didChange with monotonic version.
	docText2 := docText + "# 结尾😀"
	if err := client.DidChange(ctx, uri, "python", 2, docText2); err != nil {
		t.Fatalf("DidChange append: %v", err)
	}
	// Calling DidOpen with newer revision on already-open doc must send didChange, NOT duplicate didOpen.
	if err := client.DidOpen(ctx, uri, "python", 3, docText); err != nil {
		t.Fatalf("DidOpen update: %v", err)
	}

	utf16Pos := Position{Line: 0, Character: 12} // "greeting" start in UTF-16
	wantUTF8Pos := Position{Line: 0, Character: 18}
	wantUTF16Range := Range{Start: Position{Line: 0, Character: 12}, End: Position{Line: 0, Character: 20}}

	hover, err := client.Hover(ctx, uri, 3, utf16Pos)
	if err != nil || hover == nil || hover.Range == nil || *hover.Range != wantUTF16Range {
		t.Fatalf("Hover = %+v, err=%v; want range %+v", hover, err, wantUTF16Range)
	}
	defs, err := client.Definition(ctx, uri, 3, utf16Pos)
	if err != nil || len(defs) != 1 || defs[0].Range != wantUTF16Range {
		t.Fatalf("Definition = %+v, err=%v; want range %+v", defs, err, wantUTF16Range)
	}
	refs, err := client.References(ctx, uri, 3, utf16Pos, true)
	if err != nil || len(refs) != 1 || refs[0].Range != wantUTF16Range {
		t.Fatalf("References = %+v, err=%v; want range %+v", refs, err, wantUTF16Range)
	}
	comps, err := client.Completion(ctx, uri, 3, utf16Pos)
	if err != nil || len(comps) != 1 || comps[0].TextEdit == nil || comps[0].TextEdit.Range != wantUTF16Range {
		t.Fatalf("Completion = %+v, err=%v; want TextEdit range %+v", comps, err, wantUTF16Range)
	}
	// AdditionalTextEdits on line 1 ("// 🚀第二行 func run() {}"): UTF-8 [17,21) -> UTF-16 [9,13)
	wantAddRange := Range{Start: Position{Line: 1, Character: 9}, End: Position{Line: 1, Character: 13}}
	if len(comps[0].AdditionalTextEdits) != 1 || comps[0].AdditionalTextEdits[0].Range != wantAddRange {
		t.Fatalf("Completion AdditionalTextEdits = %+v, want %+v", comps[0].AdditionalTextEdits, wantAddRange)
	}
	prep, err := client.PrepareRename(ctx, uri, 3, utf16Pos)
	if err != nil || prep == nil || prep.Range != wantUTF16Range {
		t.Fatalf("PrepareRename (bare Range) = %+v, err=%v; want %+v", prep, err, wantUTF16Range)
	}
	wsEdit, err := client.Rename(ctx, uri, 3, utf16Pos, "salutation")
	if err != nil || wsEdit == nil || len(wsEdit.Changes[uri]) != 1 || wsEdit.Changes[uri][0].Range != wantUTF16Range {
		t.Fatalf("Rename = %+v, err=%v; want %+v", wsEdit, err, wantUTF16Range)
	}
	hints, err := client.InlayHints(ctx, uri, 3, Range{Start: Position{Line: 0, Character: 0}, End: Position{Line: 2, Character: 0}})
	if err != nil || len(hints) != 1 || hints[0].Position != (Position{Line: 0, Character: 20}) {
		t.Fatalf("InlayHints = %+v, err=%v; want pos (0,20)", hints, err)
	}
	sem, err := client.SemanticTokensFull(ctx, uri, 3)
	wantSem := []uint32{
		0, 0, 7, 1, 0,
		0, 12, 8, 2, 0,
		1, 14, 3, 3, 0,
	}
	if err != nil || sem == nil || !slices.Equal(sem.Data, wantSem) {
		t.Fatalf("SemanticTokensFull = %v, err=%v; want %v", sem, err, wantSem)
	}
	syms, err := client.DocumentSymbol(ctx, uri, 3)
	wantChildRange := Range{Start: Position{Line: 1, Character: 14}, End: Position{Line: 1, Character: 17}}
	if err != nil || len(syms) != 1 || syms[0].Range != wantUTF16Range || len(syms[0].Children) != 1 || syms[0].Children[0].Range != wantChildRange {
		t.Fatalf("DocumentSymbol = %+v, err=%v", syms, err)
	}
	colors, err := client.DocumentColor(ctx, uri, 3)
	if err != nil || len(colors) != 1 || colors[0].Range != wantUTF16Range {
		t.Fatalf("DocumentColor = %+v, err=%v; want %+v", colors, err, wantUTF16Range)
	}
	folds, err := client.FoldingRange(ctx, uri, 3)
	if err != nil || len(folds) != 1 || folds[0].StartCharacter == nil || *folds[0].StartCharacter != 12 || folds[0].EndCharacter == nil || *folds[0].EndCharacter != 20 {
		t.Fatalf("FoldingRange = %+v, err=%v; want [12, 20]", folds, err)
	}
	actions, err := client.CodeAction(ctx, uri, 3, wantUTF16Range, nil)
	if err != nil || len(actions) != 1 || actions[0].Edit == nil || actions[0].Edit.Changes[uri][0].Range != wantUTF16Range || actions[0].Diagnostics[0].Range != wantUTF16Range {
		t.Fatalf("CodeAction = %+v, err=%v", actions, err)
	}

	// Verify wire positions sent to UTF-8 server were converted from UTF-16 to UTF-8 bytes.
	mu.Lock()
	if sawHoverPos != wantUTF8Pos || sawDefPos != wantUTF8Pos || sawRefPos != wantUTF8Pos || sawCompPos != wantUTF8Pos || sawRenamePos != wantUTF8Pos {
		t.Fatalf("wire positions mismatch: hover=%+v def=%+v ref=%+v comp=%+v rename=%+v; want %+v",
			sawHoverPos, sawDefPos, sawRefPos, sawCompPos, sawRenamePos, wantUTF8Pos)
	}
	wantUTF8Range := Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}}
	if sawCodeActRange != wantUTF8Range {
		t.Fatalf("codeAction wire range = %+v, want %+v", sawCodeActRange, wantUTF8Range)
	}
	if got := srv.callCount("textDocument/didOpen"); got != 1 {
		t.Fatalf("didOpenCount = %d, want 1 (no duplicate didOpen)", got)
	}
	if got := srv.callCount("textDocument/didChange"); got != 2 {
		t.Fatalf("didChangeCount = %d, want 2 (append + idempotent DidOpen update)", got)
	}
	mu.Unlock()

	// Test diagnostics wire UTF-8 -> UTF-16 AND strict notification arrival order.
	for i := 1; i <= 10; i++ {
		srv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
			URI: uri,
			Diagnostics: []Diagnostic{{
				Range:   Range{Start: Position{Line: 0, Character: 18}, End: Position{Line: 0, Character: 26}},
				Message: strings.Repeat("e", i),
			}},
		})
	}
	for i := 1; i <= 10; i++ {
		select {
		case p := <-diagCh:
			if len(p.Diagnostics) != 1 || p.Diagnostics[0].Range != wantUTF16Range || len(p.Diagnostics[0].Message) != i {
				t.Fatalf("diagnostic %d out-of-order or wrong range: %+v", i, p)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("timed out waiting for diagnostic %d", i)
		}
	}
}

func TestRound3RouterNoDuplicateDidOpenAndStopNoLeak(t *testing.T) {
	before := runtime.NumGoroutine()
	root := t.TempDir()
	uri := FileURI(filepath.Join(root, "app.py"))

	var mu sync.Mutex
	var diagEvents []PublishDiagnosticsParams

	router := NewRouter(func(u string, merged []Diagnostic) {
		mu.Lock()
		diagEvents = append(diagEvents, PublishDiagnosticsParams{URI: u, Diagnostics: merged})
		mu.Unlock()
	})

	// Use proper StreamOpener with mock server.
	var activeSrv *mockLSPServer
	s := NewSession(SessionOptions{
		Root:           root,
		Spec:           ServerSpec{ID: "py-mock", Name: "PyMock", Languages: []string{"python"}},
		InitialBackoff: 5 * time.Second, // long backoff to verify Stop() wakes immediately!
		StreamOpener: func(context.Context) (io.ReadWriteCloser, func(), error) {
			cEnd, srv := startMockServer(map[string]any{
				"positionEncoding": "utf-8",
				"textDocumentSync": SyncIncremental,
				"hoverProvider":    true,
			}, nil)
			mu.Lock()
			activeSrv = srv
			mu.Unlock()
			return cEnd, srv.close, nil
		},
		Hooks: ClientHooks{
			CallerEncoding: EncodingUTF16,
			OnDiagnostics:  router.PublishDiagnostics,
		},
	})
	router.AddSession(s)

	if err := router.DidOpen(context.Background(), uri, "python", 1, "x = 1\n"); err != nil {
		t.Fatalf("Router.DidOpen: %v", err)
	}
	// Give mock server a brief moment to record notifications.
	time.Sleep(50 * time.Millisecond)
	mu.Lock()
	srv := activeSrv
	mu.Unlock()
	if opens := srv.callCount("textDocument/didOpen"); opens != 1 {
		t.Fatalf("Router.DidOpen sent %d textDocument/didOpen notifications, want 1", opens)
	}

	// Publish a diagnostic, then DidClose should clear diagnostics for that URI.
	srv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI:         uri,
		Diagnostics: []Diagnostic{{Message: "err"}},
	})
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && len(router.DiagnosticsForURI(uri)) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	if len(router.DiagnosticsForURI(uri)) != 1 {
		t.Fatalf("expected 1 diagnostic before DidClose")
	}
	if err := router.DidClose(context.Background(), uri, "python"); err != nil {
		t.Fatalf("DidClose: %v", err)
	}
	if got := router.DiagnosticsForURI(uri); len(got) != 0 {
		t.Fatalf("diagnostics after DidClose = %+v, want empty", got)
	}

	// Simulate unexpected server crash -> session enters 5s backoff -> StopAll must return immediately
	// and release the watchDisconnect goroutine without waiting 5s!
	srv.close()
	time.Sleep(40 * time.Millisecond)
	stopStart := time.Now()
	router.StopAll(context.Background())
	if elapsed := time.Since(stopStart); elapsed > time.Second {
		t.Fatalf("StopAll took %v during crash backoff, expected immediate shutdown", elapsed)
	}
	// Delayed publishDiagnostics after StopAll must be ignored.
	router.PublishDiagnostics("py-mock", PublishDiagnosticsParams{URI: uri, Diagnostics: []Diagnostic{{Message: "stale"}}})
	if got := router.DiagnosticsForURI(uri); len(got) != 0 {
		t.Fatalf("diagnostics leaked after StopAll: %+v", got)
	}

	// Settle goroutines and ensure no leak.
	settleDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(settleDeadline) {
		runtime.GC()
		if runtime.NumGoroutine() <= before+2 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+2 {
		t.Fatalf("goroutine leak after LSP session stop: before=%d after=%d", before, after)
	}
}

func TestRound3SymlinkPathDocumentLookup(t *testing.T) {
	realDir := t.TempDir()
	realDir, err := filepath.EvalSymlinks(realDir)
	if err != nil {
		t.Fatal(err)
	}
	linkParent := t.TempDir()
	linkDir := filepath.Join(linkParent, "symproj")
	if err := os.Symlink(realDir, linkDir); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	filePath := filepath.Join(realDir, "main.py")
	if err := os.WriteFile(filePath, []byte("# disk\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	linkURI := FileURI(filepath.Join(linkDir, "main.py"))
	realURI := FileURI(filePath)

	cEnd, srv := startMockServer(map[string]any{
		"positionEncoding": "utf-8",
		"textDocumentSync": SyncIncremental,
	}, nil)
	defer srv.close()

	diagCh := make(chan PublishDiagnosticsParams, 4)
	client, err := StartClient(context.Background(), linkDir, ServerSpec{ID: "sym-mock", Name: "SymMock"}, cEnd, ClientHooks{
		CallerEncoding: EncodingUTF16,
		OnDiagnostics: func(_ string, p PublishDiagnosticsParams) {
			diagCh <- p
		},
	})
	if err != nil {
		t.Fatalf("StartClient: %v", err)
	}
	defer func() { _ = client.Shutdown(context.Background()) }()

	// Open unsaved buffer with CJK + emoji via symlink URI, then receive diagnostic on realpath URI.
	unsaved := "# 中文😀\nx = foo\n"
	if err := client.DidOpen(context.Background(), linkURI, "python", 1, unsaved); err != nil {
		t.Fatalf("DidOpen: %v", err)
	}
	// Line 0 UTF-8: "# 中文😀" -> byte 12 (end), UTF-16: 6
	srv.notify("textDocument/publishDiagnostics", PublishDiagnosticsParams{
		URI: realURI,
		Diagnostics: []Diagnostic{{
			Range:   Range{Start: Position{Line: 0, Character: 0}, End: Position{Line: 0, Character: 12}},
			Message: "comment",
		}},
	})
	select {
	case p := <-diagCh:
		if len(p.Diagnostics) != 1 || p.Diagnostics[0].Range.End.Character != 6 {
			t.Fatalf("symlink diagnostic UTF-16 end = %+v, want 6 (using unsaved buffer)", p.Diagnostics)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for symlink diagnostic")
	}
}
