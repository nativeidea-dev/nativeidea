package lsp

import (
	"context"
	"encoding/json"
	"io"
	"testing"
)

func TestApplyTextEditsUTF16AndUTF8(t *testing.T) {
	text := "a = '😀'\nb = 2\n"
	// Replace '😀' (UTF-16 cols 4..8: quote + 2 UTF-16 units + quote) with "ok"
	edits := []TextEdit{
		{
			Range: Range{
				Start: Position{Line: 0, Character: 4},
				End:   Position{Line: 0, Character: 8},
			},
			NewText: `"ok"`,
		},
		{
			Range: Range{
				Start: Position{Line: 1, Character: 4},
				End:   Position{Line: 1, Character: 5},
			},
			NewText: "42",
		},
	}
	got, err := ApplyTextEdits(text, edits, EncodingUTF16)
	if err != nil {
		t.Fatalf("ApplyTextEdits failed: %v", err)
	}
	want := "a = \"ok\"\nb = 42\n"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}

	// Overlapping edits must fail cleanly
	_, err = ApplyTextEdits("abcdef", []TextEdit{
		{Range: Range{Start: Position{0, 1}, End: Position{0, 4}}, NewText: "X"},
		{Range: Range{Start: Position{0, 3}, End: Position{0, 5}}, NewText: "Y"},
	}, EncodingUTF8)
	if err == nil {
		t.Fatal("expected overlapping edits to fail")
	}
}

func TestRouterCodeActionWithKindsAndPreferredFormatting(t *testing.T) {
	var seenOnly []string

	makeServer := func(id string, role ServerRole, prio int) *Session {
		caps := map[string]any{
			"positionEncoding":                "utf-16",
			"textDocumentSync":                1,
			"codeActionProvider":              true,
			"documentFormattingProvider":      true,
			"documentRangeFormattingProvider": true,
		}
		spec := ServerSpec{
			ID:        id,
			Name:      id,
			Languages: []string{"python"},
			Role:      role,
			Priority:  prio,
		}
		return NewSession(SessionOptions{
			Root:    "/workspace",
			Spec:    spec,
			Trusted: func() bool { return true },
			StreamOpener: func(ctx context.Context) (io.ReadWriteCloser, func(), error) {
				stream, srv := startMockServer(caps, func(s *mockLSPServer, method string, params json.RawMessage, _ json.RawMessage) (any, bool) {
					switch method {
					case "textDocument/codeAction":
						var p struct {
							TextDocument struct{ URI string } `json:"textDocument"`
							Context      struct {
								Only []string `json:"only"`
							} `json:"context"`
						}
						_ = json.Unmarshal(params, &p)
						if id == "ruff" {
							seenOnly = append(seenOnly, p.Context.Only...)
							return []map[string]any{{
								"title": "Organize Imports",
								"kind":  "source.organizeImports.ruff",
								"edit": map[string]any{
									"changes": map[string]any{
										p.TextDocument.URI: []map[string]any{{
											"range":   map[string]any{"start": map[string]int{"line": 0, "character": 0}, "end": map[string]int{"line": 0, "character": 1}},
											"newText": "X",
										}},
									},
								},
							}}, true
						}
						return []map[string]any{}, true
					case "textDocument/formatting", "textDocument/rangeFormatting":
						return []map[string]any{{
							"range":   map[string]any{"start": map[string]int{"line": 0, "character": 0}, "end": map[string]int{"line": 0, "character": 1}},
							"newText": id,
						}}, true
					default:
						return nil, false
					}
				})
				return stream, func() { srv.close() }, nil
			},
		})
	}

	router := NewRouter(nil)
	router.AddSession(makeServer("basedpyright", RolePrimary, 100))
	router.AddSession(makeServer("ruff", RoleAuxiliary, 110))
	t.Cleanup(func() { router.StopAll(context.Background()) })

	ctx := context.Background()
	uri := FileURI("/workspace/app.py")
	if err := router.DidOpen(ctx, uri, "python", 1, "x=1\n"); err != nil {
		t.Fatal(err)
	}

	// ActiveServerIDs orders ruff ahead of basedpyright by priority
	ids := router.ActiveServerIDs("python", uri, CapFormatting)
	if len(ids) != 2 || ids[0] != "ruff" || ids[1] != "basedpyright" {
		t.Fatalf("ActiveServerIDs = %v, want [ruff basedpyright]", ids)
	}

	// CodeActionWithKinds passes only filter
	actions, err := router.CodeActionWithKinds(ctx, uri, "python", 1, Range{}, nil, []string{"source.organizeImports"})
	if err != nil {
		t.Fatalf("CodeActionWithKinds failed: %v", err)
	}
	if len(actions) != 1 || actions[0].ServerID != "ruff" || len(seenOnly) != 1 || seenOnly[0] != "source.organizeImports" {
		t.Fatalf("unexpected source code action result: actions=%+v seenOnly=%v", actions, seenOnly)
	}

	// FormattingWithPreferred honors explicit server preference
	edits, winner, err := router.FormattingWithPreferred(ctx, uri, "python", 1, "basedpyright", FormattingOptions{TabSize: 4, InsertSpaces: true})
	if err != nil || winner != "basedpyright" || len(edits) != 1 || edits[0].NewText != "basedpyright" {
		t.Fatalf("FormattingWithPreferred = (%+v, %q, %v)", edits, winner, err)
	}

	// Default Formatting routes to highest-priority single winner (ruff)
	edits, winner, err = router.Formatting(ctx, uri, "python", 1, FormattingOptions{TabSize: 4, InsertSpaces: true})
	if err != nil || winner != "ruff" || len(edits) != 1 || edits[0].NewText != "ruff" {
		t.Fatalf("Formatting = (%+v, %q, %v)", edits, winner, err)
	}
}
