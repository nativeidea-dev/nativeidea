package workbench

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// runMockPythonLSPServer runs as a real stdio child process when invoked by TestMain
// with GO_WANT_MOCK_PYTHON_LSP=basedpyright or GO_WANT_MOCK_PYTHON_LSP=ruff.
// This lets end-to-end workbench tests run real OS stdio LSP processes hermetically
// without internet access or pre-installed basedpyright/ruff binaries.
func runMockPythonLSPServer(role string) {
	logFile := os.Getenv("GO_MOCK_PYTHON_LSP_LOG")
	record := func(event map[string]any) {
		if logFile == "" {
			return
		}
		b, err := json.Marshal(event)
		if err != nil {
			return
		}
		f, err := os.OpenFile(logFile, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o644)
		if err != nil {
			return
		}
		_, _ = f.Write(append(b, '\n'))
		_ = f.Close()
	}

	br := bufio.NewReader(os.Stdin)
	writeMsg := func(msg map[string]any) {
		body, err := json.Marshal(msg)
		if err != nil {
			return
		}
		_, _ = fmt.Fprintf(os.Stdout, "Content-Length: %d\r\n\r\n", len(body))
		_, _ = os.Stdout.Write(body)
	}

	readMsg := func() ([]byte, error) {
		contentLen := 0
		for {
			line, err := br.ReadString('\n')
			if err != nil {
				return nil, err
			}
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				break
			}
			if k, v, ok := strings.Cut(line, ":"); ok && strings.EqualFold(strings.TrimSpace(k), "Content-Length") {
				contentLen, _ = strconv.Atoi(strings.TrimSpace(v))
			}
		}
		if contentLen <= 0 {
			return nil, io.EOF
		}
		buf := make([]byte, contentLen)
		_, err := io.ReadFull(br, buf)
		return buf, err
	}

	docs := make(map[string]string)
	var rootURI string

	publishFor := func(uri, text string) {
		if role == "basedpyright" {
			// Publish a type diagnostic on line containing "greet("
			lineIdx := 0
			for i, line := range strings.Split(text, "\n") {
				if strings.Contains(line, "greet") {
					lineIdx = i
					break
				}
			}
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"method":  "textDocument/publishDiagnostics",
				"params": map[string]any{
					"uri": uri,
					"diagnostics": []map[string]any{{
						"range": map[string]any{
							"start": map[string]any{"line": lineIdx, "character": 0},
							"end":   map[string]any{"line": lineIdx, "character": 5},
						},
						"severity": 1,
						"code":     "reportGeneralTypeIssues",
						"source":   "basedpyright",
						"message":  "Type mismatch in greet call",
					}},
				},
			})
			return
		}
		if role == "ruff" {
			var diags []map[string]any
			for i, line := range strings.Split(text, "\n") {
				if strings.Contains(line, "import os") {
					diags = append(diags, map[string]any{
						"range": map[string]any{
							"start": map[string]any{"line": i, "character": 0},
							"end":   map[string]any{"line": i, "character": len("import os")},
						},
						"severity": 2,
						"code":     "F401",
						"source":   "Ruff",
						"message":  "`os` imported but unused",
					})
					break
				}
			}
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"method":  "textDocument/publishDiagnostics",
				"params": map[string]any{
					"uri":         uri,
					"diagnostics": diags,
				},
			})
		}
	}

	for {
		raw, err := readMsg()
		if err != nil {
			os.Exit(0)
		}
		var msg struct {
			ID     json.RawMessage `json:"id"`
			Method string          `json:"method"`
			Params json.RawMessage `json:"params"`
			Result json.RawMessage `json:"result"`
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		if msg.Method == "" {
			// Response to a server->client request (e.g. workspace/configuration).
			if len(msg.Result) > 0 {
				var res any
				_ = json.Unmarshal(msg.Result, &res)
				record(map[string]any{"server": role, "event": "workspace/configuration.result", "result": res})
			}
			continue
		}

		switch msg.Method {
		case "initialize":
			var p struct {
				RootURI               string         `json:"rootUri"`
				InitializationOptions map[string]any `json:"initializationOptions"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			rootURI = p.RootURI
			record(map[string]any{"server": role, "event": "initialize", "initOptions": p.InitializationOptions})
			var caps map[string]any
			if role == "basedpyright" {
				caps = map[string]any{
					"positionEncoding":   "utf-16",
					"textDocumentSync":   map[string]any{"change": 1, "save": true},
					"completionProvider": map[string]any{"triggerCharacters": []string{"."}},
					"definitionProvider": true,
					"referencesProvider": true,
					"hoverProvider":      true,
					"inlayHintProvider":  true,
					"codeActionProvider": true,
					"renameProvider":     map[string]any{"prepareProvider": true},
				}
			} else {
				caps = map[string]any{
					"positionEncoding":                "utf-8",
					"textDocumentSync":                map[string]any{"change": 1, "save": true},
					"codeActionProvider":              true,
					"hoverProvider":                   true,
					"documentFormattingProvider":      true,
					"documentRangeFormattingProvider": true,
				}
			}
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": map[string]any{"capabilities": caps}})

		case "initialized":
			if role == "basedpyright" {
				// Actively query workspace/configuration for "python" section just like real basedpyright!
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      9001,
					"method":  "workspace/configuration",
					"params": map[string]any{
						"items": []map[string]any{{"section": "python"}},
					},
				})
			}

		case "workspace/didChangeConfiguration":
			var p struct {
				Settings map[string]any `json:"settings"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			record(map[string]any{"server": role, "event": "didChangeConfiguration", "settings": p.Settings})

		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			docs[p.TextDocument.URI] = p.TextDocument.Text
			record(map[string]any{"server": role, "event": "didOpen", "uri": p.TextDocument.URI})
			publishFor(p.TextDocument.URI, p.TextDocument.Text)

		case "textDocument/didChange":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				ContentChanges []struct {
					Text string `json:"text"`
				} `json:"contentChanges"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if len(p.ContentChanges) > 0 {
				docs[p.TextDocument.URI] = p.ContentChanges[len(p.ContentChanges)-1].Text
				publishFor(p.TextDocument.URI, docs[p.TextDocument.URI])
			}

		case "textDocument/didSave":
			record(map[string]any{"server": role, "event": "didSave"})

		case "textDocument/didClose":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			delete(docs, p.TextDocument.URI)

		case "textDocument/completion":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				Position lsp.Position `json:"position"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			startCol := max(0, p.Position.Character-2)
			label := "greet_user"
			if strings.Contains(docs[p.TextDocument.URI], "welcome") {
				label = "welcome_user"
			}
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": []map[string]any{{
					"label":  label,
					"kind":   3,
					"detail": "(name: str) -> str",
					"textEdit": map[string]any{
						"range": map[string]any{
							"start": map[string]any{"line": p.Position.Line, "character": startCol},
							"end":   map[string]any{"line": p.Position.Line, "character": p.Position.Character},
						},
						"newText": label,
					},
				}},
			})

		case "textDocument/definition":
			helperURI := strings.TrimSuffix(rootURI, "/") + "/helper.py"
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": []map[string]any{{
					"uri": helperURI,
					"range": map[string]any{
						"start": map[string]any{"line": 0, "character": 4},
						"end":   map[string]any{"line": 0, "character": 9},
					},
				}},
			})

		case "textDocument/references":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			helperURI := strings.TrimSuffix(rootURI, "/") + "/helper.py"
			lineIdx, colStart := findSubstringUTF16(docs[p.TextDocument.URI], "greet")
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": []map[string]any{
					{
						"uri": helperURI,
						"range": map[string]any{
							"start": map[string]any{"line": 0, "character": 4},
							"end":   map[string]any{"line": 0, "character": 9},
						},
					},
					{
						"uri": p.TextDocument.URI,
						"range": map[string]any{
							"start": map[string]any{"line": lineIdx, "character": colStart},
							"end":   map[string]any{"line": lineIdx, "character": colStart + 5},
						},
					},
				},
			})

		case "textDocument/hover":
			if role == "basedpyright" {
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": map[string]any{
						"contents": map[string]any{
							"kind":  "markdown",
							"value": "```python\ndef greet(name: str) -> str\n```\nGreets the caller cleanly.",
						},
					},
				})
			} else {
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			}

		case "textDocument/inlayHint":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			lineIdx, col := findSubstringUTF16(docs[p.TextDocument.URI], "greet")
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": []map[string]any{{
					"position":    map[string]any{"line": lineIdx, "character": col + 6},
					"label":       "name=",
					"kind":        2,
					"paddingLeft": false,
				}},
			})

		case "textDocument/codeAction":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				Context struct {
					Only []string `json:"only"`
				} `json:"context"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			if role == "basedpyright" {
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": []map[string]any{{
						"title": "Add explicit type annotation (basedpyright)",
						"kind":  "quickfix",
					}},
				})
			} else {
				text := docs[p.TextDocument.URI]
				lines := strings.Split(text, "\n")
				var actions []map[string]any
				wantsKind := func(prefix string) bool {
					if len(p.Context.Only) == 0 {
						return false
					}
					for _, k := range p.Context.Only {
						if k == prefix || strings.HasPrefix(k, prefix+".") {
							return true
						}
					}
					return false
				}
				if wantsKind("source.organizeImports") {
					// Sort adjacent "import sys" followed by "import math" -> "import math\nimport sys"
					for i := 0; i+1 < len(lines); i++ {
						if strings.TrimSpace(lines[i]) == "import sys" && strings.TrimSpace(lines[i+1]) == "import math" {
							actions = append(actions, map[string]any{
								"title": "Organize Imports (Ruff)",
								"kind":  "source.organizeImports.ruff",
								"edit": map[string]any{
									"changes": map[string]any{
										p.TextDocument.URI: []map[string]any{{
											"range": map[string]any{
												"start": map[string]any{"line": i, "character": 0},
												"end":   map[string]any{"line": i + 2, "character": 0},
											},
											"newText": "import math\nimport sys\n",
										}},
									},
								},
							})
							break
						}
					}
				} else if wantsKind("source.fixAll") {
					// Fix "== None" -> "is None"
					for i, line := range lines {
						if idx := strings.Index(line, "== None"); idx >= 0 {
							actions = append(actions, map[string]any{
								"title": "Fix all safe issues (Ruff)",
								"kind":  "source.fixAll.ruff",
								"edit": map[string]any{
									"changes": map[string]any{
										p.TextDocument.URI: []map[string]any{{
											"range": map[string]any{
												"start": map[string]any{"line": i, "character": idx},
												"end":   map[string]any{"line": i, "character": idx + len("== None")},
											},
											"newText": "is None",
										}},
									},
								},
							})
							break
						}
					}
				} else {
					// Ruff quick fix: remove "import os\n" on line 1 (after unicode comment line 0)
					lineIdx := -1
					for i, line := range lines {
						if strings.TrimSpace(line) == "import os" {
							lineIdx = i
							break
						}
					}
					if lineIdx >= 0 {
						actions = append(actions, map[string]any{
							"title": "Remove unused import os (Ruff F401)",
							"kind":  "quickfix",
							"edit": map[string]any{
								"changes": map[string]any{
									p.TextDocument.URI: []map[string]any{{
										"range": map[string]any{
											"start": map[string]any{"line": lineIdx, "character": 0},
											"end":   map[string]any{"line": lineIdx + 1, "character": 0},
										},
										"newText": "",
									}},
								},
							},
						})
					}
				}
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": actions})
			}

		case "textDocument/formatting":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			record(map[string]any{"server": role, "event": "formatting", "uri": p.TextDocument.URI})
			text := docs[p.TextDocument.URI]
			formatted := strings.ReplaceAll(text, "x=1+2", "x = 1 + 2")
			formatted = strings.ReplaceAll(formatted, "y=3+4", "y = 3 + 4")
			if formatted == text {
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": []any{}})
			} else {
				lines := strings.Split(text, "\n")
				lastLine := max(0, len(lines)-1)
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"id":      msg.ID,
					"result": []map[string]any{{
						"range": map[string]any{
							"start": map[string]any{"line": 0, "character": 0},
							"end":   map[string]any{"line": lastLine, "character": len(lines[lastLine])},
						},
						"newText": formatted,
					}},
				})
			}

		case "textDocument/rangeFormatting":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				Range lsp.Range `json:"range"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			record(map[string]any{"server": role, "event": "rangeFormatting", "uri": p.TextDocument.URI})
			text := docs[p.TextDocument.URI]
			lines := strings.Split(text, "\n")
			var edits []map[string]any
			for i := p.Range.Start.Line; i <= p.Range.End.Line && i < len(lines); i++ {
				if i < 0 {
					continue
				}
				replaced := strings.ReplaceAll(lines[i], "x=1+2", "x = 1 + 2")
				replaced = strings.ReplaceAll(replaced, "y=3+4", "y = 3 + 4")
				if replaced != lines[i] {
					edits = append(edits, map[string]any{
						"range": map[string]any{
							"start": map[string]any{"line": i, "character": 0},
							"end":   map[string]any{"line": i, "character": len(lines[i])},
						},
						"newText": replaced,
					})
				}
			}
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": edits})

		case "textDocument/rename":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				NewName string `json:"newName"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			helperURI := strings.TrimSuffix(rootURI, "/") + "/helper.py"
			lineIdx, colStart := findSubstringUTF16(docs[p.TextDocument.URI], "greet")
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"documentChanges": []map[string]any{
						{
							"textDocument": map[string]any{"uri": p.TextDocument.URI},
							"edits": []map[string]any{{
								"range": map[string]any{
									"start": map[string]any{"line": lineIdx, "character": colStart},
									"end":   map[string]any{"line": lineIdx, "character": colStart + len("greet")},
								},
								"newText": p.NewName,
							}},
						},
						{
							"textDocument": map[string]any{"uri": helperURI},
							"edits": []map[string]any{{
								"range": map[string]any{
									"start": map[string]any{"line": 0, "character": 4},
									"end":   map[string]any{"line": 0, "character": 4 + len("greet")},
								},
								"newText": p.NewName,
							}},
						},
					},
				},
			})

		case "shutdown":
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
		case "exit":
			os.Exit(0)
		}
	}
}

func findSubstringUTF16(text, needle string) (line, col int) {
	idx := strings.Index(text, needle)
	if idx < 0 {
		return 0, 0
	}
	pos := lsp.OffsetToPosition(text, idx, lsp.EncodingUTF16)
	return pos.Line, pos.Character
}

func makeMockLSPWrapper(t *testing.T, dir, binName, role, logFile string) string {
	t.Helper()
	testExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	scriptPath := filepath.Join(dir, binName)
	script := fmt.Sprintf("#!/bin/sh\nexport GO_WANT_MOCK_PYTHON_LSP=%q\nexport GO_MOCK_PYTHON_LSP_LOG=%q\nexec %q\n", role, logFile, testExe)
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock lsp wrapper %s: %v", binName, err)
	}
	return scriptPath
}

func makeFakeVenvFixture(t *testing.T, envDir, version string, pkgs map[string]string) (pythonPath, sitePackages, sampleLibFile string) {
	t.Helper()
	pythonPath = filepath.Join(envDir, "bin", "python")
	sitePackages = filepath.Join(envDir, "lib", "python3.12", "site-packages")
	if err := os.MkdirAll(filepath.Dir(pythonPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(sitePackages, 0o755); err != nil {
		t.Fatal(err)
	}
	// Fake python executable that responds to -I -c probe with JSON pointing to sitePackages.
	probeJSON := fmt.Sprintf(`{"version":"%s","prefix":"%s","basePrefix":"/usr","stdlib":"","sitePackages":["%s"]}`,
		version, envDir, filepath.ToSlash(sitePackages))
	pyScript := fmt.Sprintf("#!/bin/sh\necho '%s'\n", probeJSON)
	if err := os.WriteFile(pythonPath, []byte(pyScript), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(envDir, "pyvenv.cfg"),
		[]byte("home = /usr/bin\nversion = "+version+"\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	for name, ver := range pkgs {
		distDir := filepath.Join(sitePackages, fmt.Sprintf("%s-%s.dist-info", name, ver))
		if err := os.MkdirAll(distDir, 0o755); err != nil {
			t.Fatal(err)
		}
		meta := fmt.Sprintf("Metadata-Version: 2.1\nName: %s\nVersion: %s\nSummary: Test package %s\n", name, ver, name)
		if err := os.WriteFile(filepath.Join(distDir, "METADATA"), []byte(meta), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	demoDir := filepath.Join(sitePackages, "demo_pkg")
	if err := os.MkdirAll(demoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	sampleLibFile = filepath.Join(demoDir, "util.py")
	if err := os.WriteFile(sampleLibFile, []byte("def helper_lib() -> int:\n    return 42\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	return pythonPath, sitePackages, sampleLibFile
}

func waitPostCondition(t *testing.T, app *nsgotest.App, timeout time.Duration, desc string, check func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		var ok bool
		app.Post(func() { ok = check() })
		app.Settle()
		if ok {
			return
		}
		time.Sleep(40 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for: %s", desc)
}

func TestPythonDualLSPSemanticWorkflowEndToEnd(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper fixture")
	}
	root := t.TempDir()
	binDir := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "lsp_events.jsonl")

	// Create two virtualenvs so we can verify initial .venv resolution AND switching interpreter in Settings.
	venv1Py, _, sampleLibFile := makeFakeVenvFixture(t, filepath.Join(root, ".venv"), "3.12.4", map[string]string{
		"requests": "2.32.3",
		"ruff":     "0.8.0",
	})
	venv2Dir := filepath.Join(t.TempDir(), "alt-venv")
	venv2Py, _, _ := makeFakeVenvFixture(t, venv2Dir, "3.13.1", map[string]string{
		"httpx": "0.28.0",
	})

	bpBin := makeMockLSPWrapper(t, binDir, "basedpyright-langserver", "basedpyright", logFile)
	ruffBin := makeMockLSPWrapper(t, binDir, "ruff", "ruff", logFile)

	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = 'demo'\n\n[tool.ruff]\nline-length = 100\n")
	writeSearchFixture(t, root, "helper.py", "def greet(name: str) -> str:\n    return f'hello {name}'\n")
	writeSearchFixture(t, root, "app.py", "# 你好 😀\nimport os\nmsg = '😀' + greet('world')\n")

	mgr, _ := newTestToolchainFixture(t, map[string]string{
		"basedpyright-langserver": bpBin,
		"ruff":                    ruffBin,
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.pythonDiscovery = func(projectRoot string, inv []workspace.PythonInterpreterEntry) workspace.PythonDiscoveryOptions {
			return workspace.PythonDiscoveryOptions{
				ProjectRoot: projectRoot,
				CustomPaths: append(inv, workspace.PythonInterpreterEntry{
					ID: venv2Py, Name: "Python 3.13.1 (alt-venv)", Path: venv2Py, Kind: workspace.PythonKindVenv, Version: "3.13.1",
				}),
				HomeDir: t.TempDir(),
				Env:     map[string]string{},
				LookPath: func(string) (string, error) {
					return "", os.ErrNotExist
				},
			}
		}
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))

	// Open trusted project & app.py.
	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.dialog", uiWait)

	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:greet", uiWait)

	// 1. Verify compact status bar chip tooltip/label reflects basedpyright + Ruff and 2-section popup lists both.
	app.WaitUntil(uiWait, func() bool {
		if !app.Exists("id:editor-lsp.status") {
			return false
		}
		lbl := app.Find("id:editor-lsp.status").Props.Label
		return strings.Contains(lbl, "basedpyright") && strings.Contains(lbl, "Ruff")
	})
	app.Press("id:editor-lsp.status")
	app.WaitFor("id:editor-lsp.popup", uiWait)
	app.WaitFor("id:editor-lsp.entry.basedpyright", uiWait)
	app.WaitFor("id:editor-lsp.entry.ruff", uiWait)
	app.WaitFor("id:editor-lsp.otherEmpty", uiWait)
	app.Press("id:editor-lsp.status")
	app.WaitForGone("id:editor-lsp.popup", uiWait)

	// 2. Verify diagnostics from BOTH basedpyright AND ruff merge cleanly without clobbering.
	deadline := time.Now().Add(5 * time.Second)
	var diagCount int
	var sawBP, sawRuff bool
	var lastDiags []editor.Diagnostic
	var bpLogs, ruffLogs []string
	var rawMap map[string][]lspDiagnosticItem
	for time.Now().Before(deadline) {
		diagCount, sawBP, sawRuff = 0, false, false
		app.Post(func() {
			tab := w.active.Get()
			if tab == nil {
				return
			}
			lastDiags = w.editorProblems(tab)
			rawMap = w.project.Get().lsp.diagnostics.Get()
			bpLogs = w.project.Get().lsp.logs("basedpyright")
			ruffLogs = w.project.Get().lsp.logs("ruff")
			for _, d := range lastDiags {
				diagCount++
				if d.Source == "basedpyright" && strings.Contains(d.Message, "Type mismatch") {
					sawBP = true
				}
				if d.Source == "Ruff" && strings.Contains(d.Message, "unused") {
					sawRuff = true
				}
			}
		})
		app.Settle()
		if diagCount == 2 && sawBP && sawRuff {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if diagCount != 2 || !sawBP || !sawRuff {
		evLog, _ := os.ReadFile(logFile)
		t.Fatalf("diagnostics = %+v (rawMap=%+v), bpLogs=%v, ruffLogs=%v, events=%s", lastDiags, rawMap, bpLogs, ruffLogs, string(evLog))
	}

	// 3. Verify basedpyright received the configured .venv interpreter path.
	app.WaitUntil(3*time.Second, func() bool {
		data, err := os.ReadFile(logFile)
		if err != nil {
			return false
		}
		text := string(data)
		return strings.Contains(text, venv1Py) && strings.Contains(text, "workspace/configuration.result")
	})

	// 4. Verify Editor › Inspections filtering hides only Ruff when ruff is disabled while keeping basedpyright.
	app.Post(func() {
		disabled := false
		prefs := w.inspectionPreferences.Get()
		if prefs.Default == nil {
			prefs.Default = map[string]inspectionOverride{}
		}
		prefs.Default["lsp:ruff"] = inspectionOverride{Enabled: &disabled}
		_ = w.inspectionPreferences.Set(prefs)
	})
	app.Settle()
	var afterDisable []editor.Diagnostic
	app.Post(func() { afterDisable = w.editorProblems(w.active.Get()) })
	app.Settle()
	if len(afterDisable) != 1 || afterDisable[0].Source != "basedpyright" {
		t.Fatalf("diagnostics after disabling ruff inspection = %+v, want only basedpyright", afterDisable)
	}
	// Restore ruff inspection.
	app.Post(func() {
		prefs := w.inspectionPreferences.Get()
		delete(prefs.Default, "lsp:ruff")
		_ = w.inspectionPreferences.Set(prefs)
	})
	app.Settle()

	// 5. Verify Inlay Hints respect Editor › Inlay Hints Python toggle.
	var hasHint bool
	app.Post(func() { hasHint = w.lspInlayHintsEnabled(w.project.Get(), w.active.Get()) })
	app.Settle()
	if !hasHint {
		t.Fatal("expected Python inlay hints enabled by default")
	}
	// Disable Python inlay hints -> lspInlayHintsEnabled becomes false.
	app.Post(func() {
		p := normalizeInlayHintPreferences(w.inlayHintPreferences.Get())
		p.DisabledLanguages = setInlayHintLanguage(p.DisabledLanguages, "python", false)
		_ = w.inlayHintPreferences.Set(p)
	})
	app.Settle()
	var pythonInlayEnabled bool
	app.Post(func() { pythonInlayEnabled = w.lspInlayHintsEnabled(w.project.Get(), w.active.Get()) })
	app.Settle()
	if pythonInlayEnabled {
		t.Fatal("expected Python inlay hints to respect Editor › Inlay Hints Python toggle")
	}

	// 6. Verify Quick Documentation / Hover on greet with multibyte Unicode prefix.
	app.Post(func() {
		tab := w.active.Get()
		lineIdx, col := findSubstringUTF16(tab.text, "greet")
		w.jumpTo(tab, editor.Position{Line: lineIdx, Column: col + 1}, false)
		w.runAction(quickDocumentationID)
	})
	app.WaitFor("id:documentation.popup", uiWait)
	app.WaitFor("id:documentation.popup >> text:Greets the caller cleanly.", uiWait)
	app.Post(func() { w.runAction(quickDocumentationID) })
	app.Settle()
	app.Key("Escape")
	app.WaitForGone("id:documentation.popup", uiWait)

	// 7. Verify Find Usages / References opens Find Usages dock across app.py & helper.py.
	app.Post(func() { w.runAction(goFindUsagesID) })
	waitPostCondition(t, app, 4*time.Second, "find usages 2 hits", func() bool {
		if active := w.project.Get().usages.active.Get(); active != nil && !active.running.Get() {
			return len(active.rows.Get()) == 2
		}
		return false
	})

	// 8. Verify Go to Declaration / Definition jumps to helper.py.
	app.Post(func() { w.focusActiveEditor() })
	app.Settle()
	app.Post(func() { w.runAction(goDeclarationID) })
	waitPostCondition(t, app, 4*time.Second, "go to declaration jumps to helper.py", func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == "helper.py"
	})

	// Switch back to app.py for Code Action, Completion, and Rename on an unsaved draft.
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:import os", uiWait)

	// 9. Verify Code Actions / Quick Fixes (Alt+Enter) aggregates basedpyright + ruff fixes and applies Ruff fix.
	app.Post(func() {
		tab := w.active.Get()
		w.jumpTo(tab, editor.Position{Line: 1, Column: 2}, false)
		w.runAction(goIntentionsID)
	})
	app.WaitFor("text:Add explicit type annotation (basedpyright)", uiWait)
	app.Find("text:Remove unused import os (Ruff F401)")
	app.Press("text:Remove unused import os (Ruff F401)")
	waitPostCondition(t, app, 4*time.Second, "ruff quick fix removes import os", func() bool {
		return !strings.Contains(w.active.Get().text, "import os")
	})

	// 10. Verify Multi-file Semantic Rename on unsaved app.py (with multibyte Unicode prefix) + closed helper.py.
	// Close helper.py first so rename tests BOTH open unsaved draft AND closed disk file!
	app.Post(func() {
		for _, tab := range w.allTabs() {
			if tab.path.Get() == "helper.py" {
				w.runTabAction(closeTabID, tab)
				break
			}
		}
		tab := w.active.Get()
		lineIdx, col := findSubstringUTF16(tab.text, "greet")
		w.jumpTo(tab, editor.Position{Line: lineIdx, Column: col + 1}, false)
		w.runAction(renameGoID)
	})
	app.WaitFor("id:rename-go-dialog", uiWait)
	app.Post(func() { w.renameGo.name.Set("welcome") })
	app.Press("id:rename-go.compute")
	app.WaitFor("id:rename-go.preview", uiWait)
	app.Press("id:rename-go.apply")
	app.WaitForGone("id:rename-go-dialog", uiWait)

	var appAfterRename string
	var hasUndo bool
	app.Post(func() {
		appAfterRename = w.active.Get().text
		hasUndo = w.project.Get().refactorUndo.Get() != nil
	})
	app.Settle()
	if !strings.Contains(appAfterRename, "msg = '😀' + welcome('world')") {
		t.Fatalf("app.py after unicode-prefixed rename = %q", appAfterRename)
	}
	helperDisk, err := os.ReadFile(filepath.Join(root, "helper.py"))
	if err != nil || !strings.Contains(string(helperDisk), "def welcome(") {
		t.Fatalf("helper.py on disk after rename = %q, err=%v", string(helperDisk), err)
	}
	if !hasUndo {
		t.Fatal("expected single undo group recorded on project refactorUndo")
	}

	// 11. Verify Completion on unsaved draft with multibyte Unicode prefix applies textEdit accurately.
	app.Post(func() {
		tab := w.active.Get()
		w.focusActiveEditor()
		lineIdx, col := findSubstringUTF16(tab.text, "welcome")
		w.jumpTo(tab, editor.Position{Line: lineIdx, Column: col + 2}, false)
		w.lspCompletion(tab, editor.CompletionRequest{
			Position:   editor.Position{Line: lineIdx, Column: col + 2},
			Offset:     2,
			QueryStart: 0,
			Query:      "we",
			Trigger:    editor.CompletionInvoked,
		})
	})
	waitPostCondition(t, app, 4*time.Second, "completion applies welcome_user", func() bool {
		return strings.Contains(w.active.Get().text, "welcome_user")
	})

	// 12. Verify External Libraries: virtual < Python 3.12.4 > node is safe (no status/error/flicker),
	// and real site-packages/demo_pkg/util.py opens read-only cleanly!
	app.DoublePress("id:folder-entries >> text:External Libraries")
	app.WaitFor("id:folder-entries >> text:< Python 3.12.4 >", uiWait)
	var errBefore string
	app.Press("id:folder-entries >> text:< Python 3.12.4 >")
	app.Settle()
	app.Post(func() { errBefore = w.statusMessage.Get() })
	app.Settle()
	if errBefore != "" {
		t.Fatalf("clicking < Python 3.12.4 > virtual node caused statusMessage: %q", errBefore)
	}
	if app.Exists("id:notifications.balloon") {
		t.Fatal("clicking < Python 3.12.4 > virtual node caused an error notification balloon")
	}
	// Open sampleLibFile through openFile (simulating double-click on expanded real file node).
	app.Post(func() { w.openFile(w.project.Get().root, sampleLibFile, false) })
	app.WaitFor("id:editor-text >> text:helper_lib", uiWait)
	var libReadOnly bool
	app.Post(func() { libReadOnly = w.active.Get().disk != nil && w.active.Get().disk.ReadOnly })
	app.Settle()
	if !libReadOnly {
		t.Fatal("expected external library util.py to open read-only")
	}

	// 13. Verify switching interpreter in Settings updates LSP configuration (didChangeConfiguration) & External Libraries!
	app.Post(func() { w.showSettingsPage(pythonDependenciesSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.python", uiWait)
	app.Post(func() {
		w.settings.python.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
			next := clonePythonSettingsDraft(dr)
			next.Project.InterpreterPath = venv2Py
			next.Project.UseGlobal = false
			return next
		})
	})
	settings.Settle()
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.WaitUntil(4*time.Second, func() bool {
		data, err := os.ReadFile(logFile)
		if err != nil {
			return false
		}
		return strings.Contains(string(data), venv2Py)
	})
	app.WaitFor("id:folder-entries >> text:< Python 3.13.1 >", uiWait)
}

func TestPythonRestrictedModeBlocksInterpreterAndLSP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper fixture")
	}
	root := t.TempDir()
	binDir := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "restricted_lsp.jsonl")

	venvPy, _, _ := makeFakeVenvFixture(t, filepath.Join(root, ".venv"), "3.12.4", map[string]string{"requests": "2.32.3"})
	// Replace fake python binary with one that writes a marker if ever executed.
	pyRanMarker := filepath.Join(t.TempDir(), "py_executed")
	if err := os.WriteFile(venvPy, []byte("#!/bin/sh\necho ran > "+pyRanMarker+"\nexit 0\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	bpBin := makeMockLSPWrapper(t, binDir, "basedpyright-langserver", "basedpyright", logFile)
	ruffBin := makeMockLSPWrapper(t, binDir, "ruff", "ruff", logFile)
	writeSearchFixture(t, root, "pyproject.toml", "[tool.ruff]\n")
	writeSearchFixture(t, root, "app.py", "import os\nx = 1\n")

	mgr, _ := newTestToolchainFixture(t, map[string]string{
		"basedpyright-langserver": bpBin,
		"ruff":                    ruffBin,
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 700))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.preview")
	app.WaitFor("id:project-trust.banner", uiWait)

	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:import os", uiWait)
	app.WaitFor("id:editor-lsp.status", uiWait)
	time.Sleep(250 * time.Millisecond)
	app.Settle()

	if got := app.Find("id:editor-lsp.status").Props.Label; !strings.Contains(got, "Restricted") {
		t.Fatalf("status label in Restricted Mode = %q, want Restricted", got)
	}
	if _, err := os.Stat(logFile); !os.IsNotExist(err) {
		t.Fatalf("LSP subprocess launched in Restricted Mode! log=%s", logFile)
	}
	if _, err := os.Stat(pyRanMarker); !os.IsNotExist(err) {
		t.Fatalf("Python interpreter subprocess executed in Restricted Mode!")
	}
}

func TestPythonSettingsPagesSearchLifecycleScopesAndNarrowLayout(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX fixture")
	}
	// 1. Verify EN + ZH-Hans Settings search finds both Python pages.
	enItems := settingsSections(locales.In("en"), "virtualenv", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(enItems, pythonDependenciesSettingsPage) {
		t.Fatal("EN Settings search for 'virtualenv' did not find Python Dependencies page")
	}
	enInv := settingsSections(locales.In("en"), "pyenv", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(enInv, pythonInterpretersSettingsPage) {
		t.Fatal("EN Settings search for 'pyenv' did not find Python Interpreters inventory page")
	}
	zhItems := settingsSections(locales.In("zh-Hans"), "解释器", true, fileIconThemeSettings{}, actionCatalog{})
	if !settingsContainsPage(zhItems, pythonDependenciesSettingsPage) || !settingsContainsPage(zhItems, pythonInterpretersSettingsPage) {
		t.Fatal("ZH-Hans Settings search for '解释器' did not find both Python settings pages")
	}

	root := t.TempDir()
	venv1Py, _, _ := makeFakeVenvFixture(t, filepath.Join(root, ".venv"), "3.12.4", map[string]string{
		"requests": "2.32.3",
		"pytest":   "8.3.0",
	})
	altPy, _, _ := makeFakeVenvFixture(t, filepath.Join(t.TempDir(), "custom-env"), "3.11.9", map[string]string{
		"flask": "3.1.0",
	})
	writeSearchFixture(t, root, "app.py", "print('hi')\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.pythonDiscovery = func(projectRoot string, inv []workspace.PythonInterpreterEntry) workspace.PythonDiscoveryOptions {
			return workspace.PythonDiscoveryOptions{
				ProjectRoot: projectRoot,
				CustomPaths: inv,
				HomeDir:     t.TempDir(),
				Env:         map[string]string{},
				LookPath:    func(string) (string, error) { return "", os.ErrNotExist },
			}
		}
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 720))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:project-trust.dialog", uiWait)
	app.Press("id:project-trust.accept")
	app.WaitForGone("id:project-trust.dialog", uiWait)

	// 2. Open Settings › Languages & Frameworks › Python › Dependencies.
	app.Post(func() { w.showSettingsPage(pythonDependenciesSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.python", uiWait)

	// Verify .dist-info packages table shows requests & pytest, and Search filters live.
	settings.WaitFor("id:settings.python.packages.row.requests", uiWait)
	settings.Find("id:settings.python.packages.row.pytest")
	settings.Type("id:settings.python.packages.search", "req")
	settings.WaitForGone("id:settings.python.packages.row.pytest", uiWait)
	settings.Find("id:settings.python.packages.row.requests")

	// 3. Test Reset on dirty draft before Apply.
	settings.Type("id:settings.python.extraPaths", "src, libs")
	settings.Settle()
	var isDirty bool
	app.Post(func() { isDirty = w.settings.python.Get().dirty(w.settings.savedPython) })
	app.Settle()
	if !isDirty {
		t.Fatal("expected editing Extra paths to mark Python settings draft dirty")
	}
	settings.Press("id:settings.reset")
	settings.Settle()
	app.Post(func() { isDirty = w.settings.python.Get().dirty(w.settings.savedPython) })
	app.Settle()
	if isDirty {
		t.Fatal("expected Reset to discard Python settings draft changes")
	}

	// 4. Test Scope switch (Global vs Project), Apply, and reopen persistence.
	settings.Press("id:settings.python.global")
	settings.Type("id:settings.python.extraPaths", "global_lib")
	settings.Press("id:settings.python.project")
	settings.Type("id:settings.python.extraPaths", "src")
	settings.Press("id:settings.apply")
	settings.Settle()

	var savedGlobal, savedProj []string
	app.Post(func() {
		savedGlobal = w.pythonPreferences.Get().ExtraPaths
		savedProj = w.pythonProjectPreferences.Get()[root].ExtraPaths
	})
	app.Settle()
	if len(savedGlobal) != 1 || savedGlobal[0] != "global_lib" || len(savedProj) != 1 || savedProj[0] != "src" {
		t.Fatalf("persisted extraPaths global=%v proj=%v", savedGlobal, savedProj)
	}

	// 5. Navigate to Python › Interpreters inventory page, add local entry, rename, Apply, Cancel check, remove.
	settings.Press("id:settings.python.manageInterpreters")
	settings.WaitFor("id:settings.pythonInterpreters", uiWait)
	settings.Press("id:settings.python.interpreters.add")
	settings.Settle()
	app.Post(func() {
		w.settings.python.Update(func(dr pythonSettingsDraft) pythonSettingsDraft {
			next := clonePythonSettingsDraft(dr)
			last := len(next.Global.Inventory) - 1
			next.Global.Inventory[last].Name = "Work Python 3.11"
			next.Global.Inventory[last].Path = altPy
			return next
		})
	})
	settings.Press("id:settings.apply")
	settings.Settle()

	var inv []workspace.PythonInterpreterEntry
	app.Post(func() { inv = w.pythonPreferences.Get().Inventory })
	app.Settle()
	if len(inv) != 1 || inv[0].Name != "Work Python 3.11" || inv[0].Path != altPy {
		t.Fatalf("persisted inventory = %+v", inv)
	}

	// Verify Cancel discards unapplied removal (select the custom inventory row first).
	settings.WaitFor("id:settings.python.interpreters.row.1 >> text:Work Python 3.11", uiWait)
	settings.Press("id:settings.python.interpreters.row.1")
	settings.WaitFor("id:settings.python.interpreters.remove", uiWait)
	settings.Press("id:settings.python.interpreters.remove")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.Post(func() { inv = w.pythonPreferences.Get().Inventory })
	app.Settle()
	if len(inv) != 1 || inv[0].Name != "Work Python 3.11" {
		t.Fatalf("Cancel should preserve inventory, got %+v", inv)
	}

	// 6. Verify narrow responsive layout on both pages without panic/clipping.
	narrowApp := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name()+".narrow", 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		nw := newWorkbench(cx)
		nw.pythonDiscovery = func(projectRoot string, inv []workspace.PythonInterpreterEntry) workspace.PythonDiscoveryOptions {
			return workspace.PythonDiscoveryOptions{
				ProjectRoot: projectRoot,
				CustomPaths: append(inv, workspace.PythonInterpreterEntry{ID: venv1Py, Name: "Python 3.12 (.venv)", Path: venv1Py, Kind: workspace.PythonKindVenv, Version: "3.12.4"}),
				HomeDir:     t.TempDir(),
				Env:         map[string]string{},
				LookPath:    func(string) (string, error) { return "", os.ErrNotExist },
			}
		}
		nw.showSettingsPage(pythonDependenciesSettingsPage)
		return nw.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(540, 680))
	narrowSettings := narrowApp.Surface("id:settings.window")
	narrowSettings.WaitFor("id:settings.python", uiWait)
	narrowSettings.Press("id:settings.python.manageInterpreters")
	narrowSettings.WaitFor("id:settings.pythonInterpreters", uiWait)
	narrowSettings.Find("id:settings.python.interpreters.list")
	narrowSettings.Find("id:settings.python.interpreters.detail")
}
