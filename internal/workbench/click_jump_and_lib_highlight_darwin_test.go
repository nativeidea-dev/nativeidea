package workbench

import (
	"image/png"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestNativeClickJumpAndPythonLibraryHighlight(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires the native macOS window host")
	}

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
		"# Workspace helper",
		"def format_banner(title: str) -> str:",
		"    return f\"=== {title} ===\"",
	}, "\n")+"\n")

	extPyPath := filepath.Join(extSite, "mylib", "engine.py")
	extPySource := strings.Join([]string{
		"# External Python library (site-packages/mylib/engine.py)",
		"from dataclasses import dataclass",
		"from typing import Dict, Optional",
		"",
		"DEFAULT_TIMEOUT: int = 30",
		"API_VERSION: str = \"v2\"",
		"",
		"@dataclass",
		"class QueryResult:",
		"    \"\"\"Structured response returned by QueryEngine.\"\"\"",
		"    status: int",
		"    payload: str",
		"    cached: bool = False",
		"",
		"class QueryEngine:",
		"    \"\"\"Client library for dispatching queries.\"\"\"",
		"",
		"    def __init__(self, endpoint: str, timeout: int = DEFAULT_TIMEOUT) -> None:",
		"        self.endpoint = endpoint",
		"        self.timeout = timeout",
		"        self._cache: Dict[str, QueryResult] = {}",
		"",
		"    def execute_query(self, query: str, limit: int = 25) -> Optional[QueryResult]:",
		"        \"\"\"Execute a query and cache the response.\"\"\"",
		"        if not query or limit <= 0:",
		"            return None",
		"        if query in self._cache:",
		"            return self._cache[query]",
		"        # Construct synthetic response",
		"        result = QueryResult(status=200, payload=f\"{self.endpoint}/{API_VERSION}?q={query}&n={limit}\")",
		"        self._cache[query] = result",
		"        return result",
	}, "\n") + "\n"
	if err := os.WriteFile(extPyPath, []byte(extPySource), 0o644); err != nil {
		t.Fatal(err)
	}

	appSrc := strings.Join([]string{
		"import helper",
		"from mylib.engine import QueryEngine",
		"",
		"def main() -> str:",
		"    banner = helper.format_banner(\"NativeIDEA\")",
		"    engine = QueryEngine(\"https://api.example.test\")",
		"    res = engine.execute_query(banner)",
		"    return res.payload if res else \"empty\"",
	}, "\n") + "\n"
	writeSearchFixture(t, root, "app.py", appSrc)

	var w *workbench
	app := startLocalProjectWithWorkbench(t, root, func(wb *workbench) { w = wb })
	chooseActionByID(t, app, "appearance.dark")
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)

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

	// Open app.py in the real macOS window.
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:editor-text >> text:execute_query", uiWait)

	// Step 1: Real macOS Cmd+Click on `format_banner` -> jumps to workspace helper.py line 2.
	bannerPt := editorPointForSubstring(t, app, w, "format_banner")
	app.PressAtWith("id:editor-text", bannerPt, core.Modifiers{Platform: true})
	waitPostCondition(t, app, 4*time.Second, "macOS Cmd+Click jumps to helper.py", func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == "helper.py" && tab.caret.Get().Line == 1
	})

	// Step 2: Navigate back to app.py and Cmd+Click on `execute_query` -> jumps into external library engine.py line 23!
	app.Key("mod+[")
	waitPostCondition(t, app, 4*time.Second, "navigate back to app.py", func() bool {
		tab := w.active.Get()
		return tab != nil && tab.path.Get() == "app.py"
	})

	execPt := editorPointForSubstring(t, app, w, "execute_query")
	app.PressAtWith("id:editor-text", execPt, core.Modifiers{Platform: true})
	waitPostCondition(t, app, 4*time.Second, "macOS Cmd+Click jumps to external engine.py:execute_query", func() bool {
		tab := w.active.Get()
		return tab != nil && sameEditorPath(tab.path.Get(), extPyPath) && tab.caret.Get().Line == 22
	})

	// Verify rich syntax highlighting on the opened external Python library file in the real macOS window!
	assertHighlightedEditorColors(t, app, "engine.py (macOS native)", map[string]core.Color{
		"False":                   core.RGB(schemeColors["syntaxKeyword"][1]),
		"@dataclass":              core.RGB(schemeColors["syntaxDecorator"][1]),
		"execute_query":           core.RGB(schemeColors["syntaxFunction"][1]),
		"v2":                      core.RGB(schemeColors["syntaxString"][1]),
		"200":                     core.RGB(schemeColors["syntaxNumber"][1]),
		"Execute a query":         core.RGB(schemeColors["syntaxDocstring"][1]),
		"External Python library": core.RGB(schemeColors["syntaxComment"][1]),
	})

	// Capture a real macOS screenshot if requested via NATIVEIDEA_CAPTURE_PYTHON_LIB_SHOT.
	if shotPath := os.Getenv("NATIVEIDEA_CAPTURE_PYTHON_LIB_SHOT"); shotPath != "" {
		app.Settle()
		shot := app.Capture()
		if captureIsBlack(shot) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
			app.Settle()
			shot = app.Capture()
		}
		if captureIsBlack(shot) {
			t.Fatalf("captured black bitmap for %s", shotPath)
		}
		if err := os.MkdirAll(filepath.Dir(shotPath), 0o755); err != nil {
			t.Fatalf("mkdir screenshot dir: %v", err)
		}
		f, err := os.Create(shotPath)
		if err != nil {
			t.Fatalf("create screenshot %s: %v", shotPath, err)
		}
		if err := png.Encode(f, shot); err != nil {
			f.Close()
			t.Fatalf("encode screenshot: %v", err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close screenshot: %v", err)
		}
	}
}
