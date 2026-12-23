package workbench

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func startLocalProjectWithWorkbench(t *testing.T, root string, capture func(*workbench), opts ...nsgotest.Option) *nsgotest.App {
	t.Helper()
	baseOpts := []nsgotest.Option{
		nsgotest.Size(1160, 740),
		nsgotest.PendingAlerts(),
	}
	if nsgotest.Target() != "macos" {
		baseOpts = append(baseOpts, nsgotest.Environment(core.Environment{
			OS:     core.OSMacOS,
			Idiom:  core.IdiomDesktop,
			Locale: "en",
		}))
	}
	baseOpts = append(baseOpts, opts...)
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		if capture != nil {
			capture(w)
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, baseOpts...)
	app.WaitFor("id:folder-entries", uiWait)
	return app
}

// primaryJumpModifier matches the modifier expected by startLocalProjectWithWorkbench,
// which configures core.OSMacOS on headless targets as well as native macOS runs.
func primaryJumpModifier() core.Modifiers {
	return core.Modifiers{Platform: true}
}

// editorPointForSubstring computes the point inside id:editor-text for the
// target substring's middle character using NSGo's real RangeBounds API.
func editorPointForSubstring(t *testing.T, app *nsgotest.App, w *workbench, needle string) core.Point {
	t.Helper()
	var pageBounds core.Bounds
	var found bool
	app.Post(func() {
		tab := w.active.Get()
		if tab == nil {
			return
		}
		line, col := findSubstringUTF16(tab.text, needle)
		if line < 0 {
			return
		}
		boxes := tab.ref.RangeBounds(editor.Range{
			Start: editor.Position{Line: line, Column: col},
			End:   editor.Position{Line: line, Column: col + workspace.UTF16Len(needle)},
		})
		if len(boxes) == 0 {
			return
		}
		pageBounds = boxes[0].Page
		found = true
	})
	app.Settle()
	if !found {
		t.Fatalf("could not compute editor coordinates for %q", needle)
	}
	editorText := app.Find("id:editor-text")
	origin := editorText.Bounds().Origin
	return core.Point{
		X: pageBounds.Origin.X + pageBounds.Size.Width/2 - origin.X,
		Y: pageBounds.Origin.Y + pageBounds.Size.Height/2 - origin.Y,
	}
}

func TestExternalLibraryExtensionsHighlightRichly(t *testing.T) {
	samples := []struct {
		name   string
		source string
		roles  []string
	}{
		{
			name:   "mylib.py",
			source: "# Module comment\nfrom typing import Optional\n\n@staticmethod\ndef compute(value: int, label: str = \"ok\") -> Optional[str]:\n    \"\"\"Docstring text.\"\"\"\n    return f\"{label}:{value}\"\n\nclass Engine:\n    def run(self) -> int:\n        return 42\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxString", "syntaxFunction", "syntaxType", "syntaxBuiltin"},
		},
		{
			name:   "stubs.pyi",
			source: "# Type stub\nfrom typing import overload\n\nclass Path:\n    def joinpath(self, *other: str) -> Path: ...\n    @overload\n    def read_text(self, encoding: str = \"utf-8\") -> str: ...\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxFunction", "syntaxType", "syntaxSelf"},
		},
		{
			name:   "pkg.go",
			source: "// Go doc comment\npackage demo\n\ntype Service struct{ Name string }\n\nfunc (s *Service) Greet() string {\n\treturn \"hello\"\n}\n",
			roles:  []string{"syntaxDocComment", "syntaxKeyword", "syntaxFunction", "syntaxString"},
		},
		{
			name:   "Service.java",
			source: "// Java comment\npublic class Service {\n    public String greet(int count) {\n        return \"hi\";\n    }\n}\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxType", "syntaxString"},
		},
		{
			name:   "index.ts",
			source: "// TS comment\nexport interface User { name: string }\nexport function greet(u: User): string { return \"hi\"; }\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxString"},
		},
		{
			name:   "lib.d.ts",
			source: "// Ambient declarations\ndeclare module \"demo\" {\n    export const VERSION: string = \"1.0\";\n    export interface Config { timeout: number; }\n    export function connect(cfg: Config): Promise<string>;\n}\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxString"},
		},
		{
			name:   "util.js",
			source: "// JS comment\nexport function greet(name) {\n  return \"hello \" + name;\n}\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxString"},
		},
		{
			name:   "lib.rs",
			source: "// Rust comment\npub struct Engine { count: usize }\npub fn start() -> &'static str { \"ok\" }\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxString", "syntaxFunction"},
		},
		{
			name:   "core.c",
			source: "/* C comment */\n#include <stdio.h>\nint add(int a, int b) { return a + b; }\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxFunction"},
		},
		{
			name:   "core.h",
			source: "// Header\n#ifndef CORE_H\n#define CORE_H\ntypedef struct { int value; } CoreBox;\nint add(int a, int b);\n#endif\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxBuiltin", "syntaxFunction"},
		},
		{
			name:   "engine.hpp",
			source: "// C++ header\nclass Engine {\npublic:\n    int compute(int x) const { return x + 1; }\n};\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxType"},
		},
		{
			name:   "Engine.swift",
			source: "// Swift comment\npublic struct Engine {\n    public func run() -> String { return \"ok\" }\n}\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxString"},
		},
		{
			name:   "Service.cs",
			source: "// C# comment\npublic class Service {\n    public string Run() => \"ok\";\n}\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxString", "syntaxType"},
		},
		{
			name:   "Service.php",
			source: "<?php\n// PHP comment\nclass Service {\n    public function run(): string { return \"ok\"; }\n}\n",
			roles:  []string{"syntaxComment", "syntaxKeyword", "syntaxString", "syntaxType"},
		},
	}

	for _, tc := range samples {
		t.Run(tc.name, func(t *testing.T) {
			ft := (filetypes.Settings{}).Detect("/external/libs/"+tc.name, tc.source)
			lang := editorLanguage(ft)
			if lang == "" || lang == filetypes.PlainText {
				t.Fatalf("%s detected as %q (editorLanguage=%q), want non-plaintext", tc.name, ft, lang)
			}
			lexer := lexers.Get(lang)
			if lexer == nil {
				lexer = lexers.Match(lang)
			}
			if lexer == nil {
				t.Fatalf("%s (language %q) has no Chroma lexer", tc.name, lang)
			}
			lines := lexEditorSyntax(context.Background(), chroma.Coalesce(lexer), tc.source, lang)
			seen := make(map[string]int)
			for _, spans := range lines {
				for _, span := range spans {
					if span.role != "" {
						seen[span.role]++
					}
				}
			}
			for _, role := range tc.roles {
				if seen[role] == 0 {
					t.Errorf("%s (%s) missing syntax role %q; got roles=%v", tc.name, lang, role, seen)
				}
			}
		})
	}
}

func TestResolveLocalPythonSymbolDefinitions(t *testing.T) {
	root := t.TempDir()
	extSite := filepath.Join(t.TempDir(), "site-packages")
	extStdlib := filepath.Join(t.TempDir(), "stdlib")
	if err := os.MkdirAll(filepath.Join(extSite, "mylib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extStdlib, 0o755); err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "helper.py", "class Greeter:\n    def greet(self, name: str) -> str:\n        return f\"hi {name}\"\n\ndef format_title(text: str) -> str:\n    return text.upper()\n")
	extClient := filepath.Join(extSite, "mylib", "client.py")
	if err := os.WriteFile(extClient, []byte("class ApiClient:\n    def fetch_data(self, endpoint: str) -> dict:\n        return {\"url\": endpoint}\n\ndef connect(url: str) -> ApiClient:\n    return ApiClient()\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	extStub := filepath.Join(extStdlib, "stubsmod.pyi")
	if err := os.WriteFile(extStub, []byte("def resolve_stub(value: int) -> str: ...\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	appSrc := strings.Join([]string{
		"import helper",
		"from mylib import client",
		"from stubsmod import resolve_stub",
		"",
		"class Worker:",
		"    def compute(self, n: int) -> int:",
		"        return n * 2",
		"    def run(self) -> str:",
		"        val = self.compute(21)",
		"        g = helper.Greeter()",
		"        msg = g.greet(\"世界😀\")",
		"        title = helper.format_title(msg)",
		"        api = client.connect(\"https://example.test\")",
		"        data = api.fetch_data(\"/items\")",
		"        stub = resolve_stub(val)",
		"        return f\"{title}:{data}:{stub}\"",
	}, "\n") + "\n"
	writeSearchFixture(t, root, "app.py", appSrc)

	snapAt := func(needle string) []workspace.SourceLocation {
		t.Helper()
		line, col := findSubstringUTF16(appSrc, needle)
		if line < 0 {
			t.Fatalf("needle %q not found", needle)
		}
		// Place cursor on the method name after any dot.
		targetCol := col
		if dot := strings.LastIndexByte(needle, '.'); dot >= 0 {
			targetCol = col + workspace.UTF16Len(needle[:dot+1]) + 1
		} else {
			targetCol = col + 1
		}
		return resolveLocalSymbolDefinitions(context.Background(), symbolNavSnapshot{
			projectRoot:   root,
			path:          "app.py",
			language:      "python",
			text:          appSrc,
			pos:           workspace.Position{Line: line, Column: targetCol},
			openTexts:     map[string]string{"app.py": appSrc},
			externalRoots: []string{extSite, extStdlib},
		})
	}

	// 1. self.compute() -> same file line 5
	if locs := snapAt("self.compute"); len(locs) != 1 || locs[0].Path != "app.py" || locs[0].Start.Line != 5 {
		t.Fatalf("self.compute -> %+v, want app.py:5", locs)
	}
	// 2. g.greet() -> helper.py line 1 (inferred g = helper.Greeter())
	if locs := snapAt("g.greet"); len(locs) != 1 || locs[0].Path != "helper.py" || locs[0].Start.Line != 1 {
		t.Fatalf("g.greet -> %+v, want helper.py:1", locs)
	}
	// 3. helper.format_title() -> helper.py line 4
	if locs := snapAt("helper.format_title"); len(locs) != 1 || locs[0].Path != "helper.py" || locs[0].Start.Line != 4 {
		t.Fatalf("helper.format_title -> %+v, want helper.py:4", locs)
	}
	// 4. client.connect() -> external site-packages mylib/client.py line 4
	if locs := snapAt("client.connect"); len(locs) != 1 || locs[0].Path != filepath.Clean(extClient) || locs[0].Start.Line != 4 {
		t.Fatalf("client.connect -> %+v, want %s:4", locs, extClient)
	}
	// 5. resolve_stub() -> external stdlib stubsmod.pyi line 0
	if locs := snapAt("resolve_stub(val)"); len(locs) != 1 || locs[0].Path != filepath.Clean(extStub) || locs[0].Start.Line != 0 {
		t.Fatalf("resolve_stub -> %+v, want %s:0", locs, extStub)
	}
}

func TestCmdClickMethodNavigationAndPythonExternalLibraryHighlight(t *testing.T) {
	root := t.TempDir()
	extSite := filepath.Join(t.TempDir(), "site-packages")
	extStdlib := filepath.Join(t.TempDir(), "stdlib")
	if err := os.MkdirAll(filepath.Join(extSite, "mylib"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(extStdlib, 0o755); err != nil {
		t.Fatal(err)
	}

	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = \"demo\"\nversion = \"0.1.0\"\n")
	writeSearchFixture(t, root, "helper.py", strings.Join([]string{
		"# Workspace helper module",
		"class Greeter:",
		"    def greet(self, name: str) -> str:",
		"        return f\"Hello, {name}!\"",
		"",
		"def summarize(text: str) -> str:",
		"    return text.strip().upper()",
	}, "\n")+"\n")

	extPyPath := filepath.Join(extSite, "mylib", "engine.py")
	extPySource := strings.Join([]string{
		"# External Python library file (site-packages)",
		"from typing import Optional",
		"",
		"DEFAULT_TIMEOUT = 30",
		"",
		"class QueryEngine:",
		"    \"\"\"Executes structured queries against an index.\"\"\"",
		"",
		"    def __init__(self, endpoint: str, timeout: int = DEFAULT_TIMEOUT) -> None:",
		"        self.endpoint = endpoint",
		"        self.timeout = timeout",
		"",
		"    @staticmethod",
		"    def build_key(prefix: str, count: int) -> str:",
		"        return f\"{prefix}-{count}\"",
		"",
		"    def execute_query(self, query: str) -> Optional[str]:",
		"        \"\"\"Run query and return formatted result.\"\"\"",
		"        if not query:",
		"            return None",
		"        return f\"{self.endpoint}?q={query}\"",
	}, "\n") + "\n"
	if err := os.WriteFile(extPyPath, []byte(extPySource), 0o644); err != nil {
		t.Fatal(err)
	}

	extPyiPath := filepath.Join(extStdlib, "typing_ext.pyi")
	extPyiSource := strings.Join([]string{
		"# External Python stub file (.pyi)",
		"from typing import Protocol, overload",
		"",
		"class SupportsClose(Protocol):",
		"    def close(self) -> None: ...",
		"",
		"@overload",
		"def decode_token(raw: bytes, encoding: str = \"utf-8\") -> str: ...",
	}, "\n") + "\n"
	if err := os.WriteFile(extPyiPath, []byte(extPyiSource), 0o644); err != nil {
		t.Fatal(err)
	}

	appSrc := strings.Join([]string{
		"import helper",
		"from mylib.engine import QueryEngine",
		"from typing_ext import decode_token",
		"",
		"def main() -> str:",
		"    note = \"中文😀\" + helper.summarize(\"ready\")",
		"    engine = QueryEngine(\"https://api.example.test\")",
		"    result = engine.execute_query(note)",
		"    token = decode_token(b\"abc\")",
		"    return f\"{result}:{token}\"",
	}, "\n") + "\n"
	writeSearchFixture(t, root, "app.py", appSrc)

	var w *workbench
	app := startLocalProjectWithWorkbench(t, root, func(wb *workbench) { w = wb })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)

	// Switch to Islands Dark (the dark theme where unhighlighted code rendered all white)
	// and configure External Libraries roots (site-packages + stdlib) on the project SDK.
	chooseActionByID(t, app, "appearance.dark")
	app.Post(func() {
		tree := w.project.Get()
		tree.pythonSDKRequest++
		tree.pythonSDK.Set(workspace.PythonInterpreter{
			Path:         "/usr/bin/python3",
			Version:      "3.12.0",
			Valid:        true,
			StdlibPath:   extStdlib,
			SitePackages: []string{extSite},
		})
	})
	app.Settle()

	// Open app.py
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:execute_query", uiWait)

	// 1. Cmd+Click (or Ctrl+Click) on workspace method `summarize` (after multibyte CJK+emoji!) -> jumps to helper.py line 6!
	sumPt := editorPointForSubstring(t, app, w, "summarize")
	app.PressAtWith("id:editor-text", sumPt, primaryJumpModifier())
	waitPostCondition(t, app, 4*time.Second, "Cmd+Click jumps to helper.py:summarize", func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == "helper.py" && tab.caret.Get().Line == 5
	})

	// Return to app.py and verify Cmd+Click on `execute_query` jumps into external library engine.py line 17!
	app.Key("mod+[")
	waitPostCondition(t, app, 4*time.Second, "navigate back to app.py", func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == "app.py"
	})

	execPt := editorPointForSubstring(t, app, w, "execute_query")
	app.PressAtWith("id:editor-text", execPt, primaryJumpModifier())
	waitPostCondition(t, app, 4*time.Second, "Cmd+Click jumps to external library engine.py:execute_query", func() bool {
		tab := w.active.Get()
		return tab != nil && sameEditorPath(tab.path.Get(), extPyPath) && tab.caret.Get().Line == 16
	})

	// Verify the external Python library file is ReadOnly AND richly syntax-highlighted (NOT all white)!
	var isReadOnly bool
	app.Post(func() {
		tab := w.active.Get()
		isReadOnly = tab != nil && tab.disk != nil && tab.disk.ReadOnly
	})
	app.Settle()
	if !isReadOnly {
		t.Fatal("expected external Python library tab to be read-only")
	}

	assertHighlightedEditorColors(t, app, "engine.py", map[string]core.Color{
		"from":                    core.RGB(schemeColors["syntaxKeyword"][1]),
		"class":                   core.RGB(schemeColors["syntaxKeyword"][1]),
		"30":                      core.RGB(schemeColors["syntaxNumber"][1]),
		"execute_query":           core.RGB(schemeColors["syntaxFunction"][1]),
		"if":                      core.RGB(schemeColors["syntaxKeyword"][1]),
		"staticmethod":            core.RGB(schemeColors["syntaxDecorator"][1]),
		"Run query and return":    core.RGB(schemeColors["syntaxDocstring"][1]),
		"External Python library": core.RGB(schemeColors["syntaxComment"][1]),
	})

	// 2. Also open the external `.pyi` stub file via Cmd+Click from app.py -> verifies `.pyi` highlighting too!
	app.Key("mod+[")
	waitPostCondition(t, app, 4*time.Second, "navigate back to app.py for pyi jump", func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == "app.py"
	})
	stubPt := editorPointForSubstring(t, app, w, "decode_token")
	app.PressAtWith("id:editor-text", stubPt, primaryJumpModifier())
	waitPostCondition(t, app, 4*time.Second, "Cmd+Click jumps to external stub typing_ext.pyi", func() bool {
		tab := w.active.Get()
		return tab != nil && sameEditorPath(tab.path.Get(), extPyiPath) && tab.caret.Get().Line == 7
	})

	assertHighlightedEditorColors(t, app, "typing_ext.pyi", map[string]core.Color{
		"from":                 core.RGB(schemeColors["syntaxKeyword"][1]),
		"class":                core.RGB(schemeColors["syntaxKeyword"][1]),
		"bytes":                core.RGB(schemeColors["syntaxBuiltin"][1]),
		"decode_token":         core.RGB(schemeColors["syntaxFunction"][1]),
		"utf-8":                core.RGB(schemeColors["syntaxString"][1]),
		"External Python stub": core.RGB(schemeColors["syntaxComment"][1]),
	})

	// 3. Verify opening an external Python library file directly (as from External Libraries tree)
	// also renders rich syntax highlighting immediately on initial layout.
	app.Post(func() {
		// Close engine.py first, then open it fresh as a read-only external library file.
		for _, tab := range w.allTabs() {
			if sameEditorPath(tab.path.Get(), extPyPath) {
				w.runTabAction(closeTabID, tab)
			}
		}
		w.openFile(w.project.Get().root, extPyPath, false)
	})
	waitPostCondition(t, app, 4*time.Second, "open external library engine.py directly", func() bool {
		tab := w.active.Get()
		return tab != nil && sameEditorPath(tab.path.Get(), extPyPath)
	})
	assertHighlightedEditorColors(t, app, "engine.py (direct open)", map[string]core.Color{
		"from":                    core.RGB(schemeColors["syntaxKeyword"][1]),
		"class":                   core.RGB(schemeColors["syntaxKeyword"][1]),
		"30":                      core.RGB(schemeColors["syntaxNumber"][1]),
		"execute_query":           core.RGB(schemeColors["syntaxFunction"][1]),
		"External Python library": core.RGB(schemeColors["syntaxComment"][1]),
	})

	// 4. Verify Editor right-click context menu contains Declaration or Usages and jumps identically.
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:execute_query", uiWait)
	app.Post(func() {
		tab := w.active.Get()
		line, col := findSubstringUTF16(tab.text, "summarize")
		w.jumpTo(tab, editor.Position{Line: line, Column: col + 2}, false)
	})
	app.Settle()
	app.RightClick("id:editor-text")
	chooseWorkbenchMenu(app, "Declaration or Usages")
	waitPostCondition(t, app, 4*time.Second, "context menu Declaration or Usages jumps to helper.py", func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == "helper.py" && tab.caret.Get().Line == 5
	})
}

func assertHighlightedEditorColors(t *testing.T, app *nsgotest.App, fileLabel string, expected map[string]core.Color) {
	t.Helper()
	plainDark := core.RGB(schemeColors["editorText"][1])
	for token, want := range expected {
		if want == plainDark {
			t.Fatalf("%s test token %q expected plain editor color", fileLabel, token)
		}
		selector := "id:document-editor >> text:" + token
		var got core.Color
		deadline := time.Now().Add(uiWait)
		for time.Now().Before(deadline) {
			if app.Exists(selector) {
				got = app.SpanStyle(selector).Color
				if got == want {
					break
				}
			}
			app.Settle()
			time.Sleep(25 * time.Millisecond)
		}
		if got != want {
			t.Fatalf("%s token %q color = %#06x, want %#06x (plainDark=%#06x)", fileLabel, token, got, want, plainDark)
		}
	}
}

func TestCmdClickGoMethodNavigation(t *testing.T) {
	if _, err := exec.LookPath("gopls"); err != nil {
		t.Skip("gopls is required")
	}
	root := t.TempDir()
	fixture := map[string]string{
		"go.work":        "go 1.22\n\nuse (\n\t./app\n\t./lib\n)\n",
		"app/go.mod":     "module example.org/app\n\ngo 1.22\n\nrequire example.org/lib v0.0.0\n",
		"lib/go.mod":     "module example.org/lib\n\ngo 1.22\n",
		"app/main.go":    "package main\n\nimport \"example.org/lib\"\n\nfunc main() { /* 中文😀 */ _ = lib.Old() }\n",
		"lib/library.go": "package lib\n\ntype Greeting struct{}\n\nfunc Old() int { return 1 }\n\nfunc New() int { return 2 }\n",
	}
	for name, contents := range fixture {
		writeSearchFixture(t, root, name, contents)
	}
	var w *workbench
	app := startLocalProjectWithWorkbench(t, root, func(wb *workbench) { w = wb })
	app.Post(func() { w.openFile(w.project.Get().root, filepath.Join("app", "main.go"), false) })
	app.WaitFor("id:editor-text >> text:lib.Old()", uiWait)

	oldPt := editorPointForSubstring(t, app, w, "Old")
	app.PressAtWith("id:editor-text", oldPt, primaryJumpModifier())
	app.WaitFor("role:tab library.go", goLanguageWait)
	waitPostCondition(t, app, uiWait, "caret on func Old in lib/library.go", func() bool {
		tab := w.active.Get()
		return tab != nil && filepath.ToSlash(tab.path.Get()) == "lib/library.go" && tab.caret.Get().Line == 4
	})
}
