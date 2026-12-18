//go:build darwin

package workbench

import (
	"fmt"
	"image/png"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	baseeditor "github.com/nsgo-dev/nsgo/base/editor"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestEditorPerLanguageColorsAndScrollPerfMacOS(t *testing.T) {
	if nsgotest.Target() != "macos" {
		t.Skip("requires a native macOS test window")
	}

	outDir := os.Getenv("NATIVEIDEA_EDITOR_COLORS_DIR")
	if outDir == "" {
		outDir = t.TempDir()
	}
	if err := os.MkdirAll(outDir, 0o755); err != nil {
		t.Fatal(err)
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.com/jetbrains-colors\n\ngo 1.24\n")

	// Showcase Go file (GoLand Dark & Light) + 1,000+ lines for scroll verification.
	var goBuf strings.Builder
	goBuf.WriteString(`package gateway

import (
	"context"
	"fmt"
	"strings"
	"time"
)

const (
	DefaultTimeout = 30 * time.Second
	MaxRetries     = 3
)

// Service coordinates API dispatch, retries, and metrics.
type Service struct {
	Name    string
	Timeout time.Duration
	Retries int
	Tags    []string
}

// NewService constructs a Gateway Service with GoLand defaults.
func NewService(name string, tags []string) *Service {
	return &Service{
		Name:    name,
		Timeout: DefaultTimeout,
		Retries: MaxRetries,
		Tags:    tags,
	}
}

// Start launches the service loop until ctx is canceled.
func (s *Service) Start(ctx context.Context) error {
	// local initialization comment
	joined := strings.Join(s.Tags, ",")
	fmt.Printf("starting %s (retries=%d, tags=%s)\n", s.Name, s.Retries, joined)
	if len(s.Name) == 0 {
		return fmt.Errorf("empty service name for timeout %v", s.Timeout)
	}
	<-ctx.Done()
	return ctx.Err()
}

`)
	for i := range 60 {
		fmt.Fprintf(&goBuf, "// HandleRequest%d processes batch %d.\n", i, i)
		fmt.Fprintf(&goBuf, "func (s *Service) HandleRequest%d(ctx context.Context, payload string, limit int) (string, error) {\n", i)
		fmt.Fprintf(&goBuf, "\tif limit <= 0 || len(payload) == 0 {\n")
		fmt.Fprintf(&goBuf, "\t\treturn \"\", fmt.Errorf(\"invalid batch %%d for %%s\", limit, s.Name)\n")
		fmt.Fprintf(&goBuf, "\t}\n")
		fmt.Fprintf(&goBuf, "\tparts := strings.Split(payload, \",\")\n")
		fmt.Fprintf(&goBuf, "\tvar results []string\n")
		fmt.Fprintf(&goBuf, "\tfor idx, item := range parts {\n")
		fmt.Fprintf(&goBuf, "\t\tif idx >= limit {\n")
		fmt.Fprintf(&goBuf, "\t\t\tbreak\n")
		fmt.Fprintf(&goBuf, "\t\t}\n")
		fmt.Fprintf(&goBuf, "\t\tresults = append(results, fmt.Sprintf(\"%%s:%%d=%%s\", s.Name, idx, strings.TrimSpace(item)))\n")
		fmt.Fprintf(&goBuf, "\t}\n")
		fmt.Fprintf(&goBuf, "\treturn strings.Join(results, \";\"), ctx.Err()\n")
		fmt.Fprintf(&goBuf, "}\n\n")
	}
	goSource := goBuf.String()
	writeSearchFixture(t, root, "service.go", goSource)

	// Showcase Python file (PyCharm Dark & Light)
	pySource := `"""PyCharm Islands syntax showcase for NativeIDEA."""

from dataclasses import dataclass
from typing import Dict, List, Optional

DEFAULT_TIMEOUT: int = 30
API_VERSION: str = "v2"


@dataclass
class QueryResult:
    """Structured response returned by QueryEngine."""
    status: int
    payload: str
    cached: bool = False


class QueryEngine:
    """Client library for dispatching cached queries."""

    def __init__(self, endpoint: str, timeout: int = DEFAULT_TIMEOUT) -> None:
        self.endpoint = endpoint
        self.timeout = timeout
        self._cache: Dict[str, QueryResult] = {}

    @classmethod
    def from_default(cls, host: str) -> "QueryEngine":
        return cls(endpoint=f"https://{host}/{API_VERSION}", timeout=15)

    @property
    def cache_size(self) -> int:
        return len(self._cache)

    def execute_query(self, query: str, limit: int = 25) -> Optional[QueryResult]:
        """Execute a query and cache the structured response."""
        if not query or limit <= 0:
            return None
        if query in self._cache:
            return self._cache[query]
        # Construct formatted response with f-string interpolation
        result = QueryResult(
            status=200,
            payload=f"{self.endpoint}?q={query}&limit={limit}",
            cached=False,
        )
        self._cache[query] = result
        return result
`
	writeSearchFixture(t, root, "engine.py", pySource)

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 820))
	app.WaitFor("id:folder-entries >> text:service.go", uiWait)

	capturePNG := func(filename string) {
		t.Helper()
		app.Settle()
		time.Sleep(180 * time.Millisecond)
		shot := app.Capture()
		if captureIsBlack(shot) {
			window := orderWelcomeCaptureWindow(t, 0, "")
			defer orderWelcomeCaptureWindow(t, window, "")
			app.Settle()
			time.Sleep(150 * time.Millisecond)
			shot = app.Capture()
		}
		if captureIsBlack(shot) {
			t.Fatalf("captured black bitmap for %s", filename)
		}
		fullPath := filepath.Join(outDir, filename)
		f, err := os.Create(fullPath)
		if err != nil {
			t.Fatalf("create %s: %v", fullPath, err)
		}
		if err := png.Encode(f, shot); err != nil {
			_ = f.Close()
			t.Fatalf("encode %s: %v", fullPath, err)
		}
		if err := f.Close(); err != nil {
			t.Fatalf("close %s: %v", fullPath, err)
		}
	}

	assertSpanStyle := func(label, selector string, want core.Color, wantItalic bool) {
		t.Helper()
		var got core.TextStyle
		app.WaitUntil(uiWait, func() bool {
			got = app.SpanStyle(selector)
			return got.Color == want && got.Font.Italic == wantItalic
		})
		if got.Color != want || got.Font.Italic != wantItalic {
			t.Fatalf("%s (%s) = (color=%#08x italic=%v), want (color=%#08x italic=%v)",
				label, selector, uint32(got.Color), got.Font.Italic, uint32(want), wantItalic)
		}
	}

	// 1. Islands Dark: Go
	app.Post(func() { wb.appearance.Set(islandsDark) })
	app.Settle()
	app.DoublePress("id:folder-entries >> text:service.go")
	app.WaitFor("id:editor-text >> text:package gateway", uiWait)

	assertSpanStyle("Go Dark keyword", "id:editor-text >> text:package", core.RGB(0xcf8e6d), false)
	assertSpanStyle("Go Dark package", "id:editor-text >> text:gateway", core.RGB(0xa9bb75), false)
	assertSpanStyle("Go Dark constant (italic)", "id:editor-text >> text:DefaultTimeout >> nth=0", core.RGB(0xc77dbb), true)
	assertSpanStyle("Go Dark constant ref (italic)", "id:editor-text >> text:MaxRetries >> nth=0", core.RGB(0xc77dbb), true)
	assertSpanStyle("Go Dark doc comment (italic)", "id:editor-text >> text:Service coordinates", core.RGB(0x5f826b), true)
	assertSpanStyle("Go Dark type", "id:editor-text >> text:Service struct", core.RGB(0x6bb7c8), false)
	assertSpanStyle("Go Dark builtin type", "id:editor-text >> text:string >> nth=0", core.RGB(0x8888c6), false)
	assertSpanStyle("Go Dark func decl", "id:editor-text >> text:NewService(", core.RGB(0x56a8f5), false)
	assertSpanStyle("Go Dark func call", "id:editor-text >> text:Printf", core.RGB(0xbda77a), false)
	assertSpanStyle("Go Dark struct field", "id:editor-text >> text:Timeout:", core.RGB(0xc77dbb), false)
	assertSpanStyle("Go Dark format verb", "id:editor-text >> text:%s >> nth=0", core.RGB(0xcf8e6d), false)
	assertSpanStyle("Go Dark line comment (upright)", "id:editor-text >> text:local initialization", core.RGB(0x7a7e85), false)
	capturePNG("go-dark.png")

	// Measure real macOS cursor line-switch latency across 30 lines on the 1,000+ line Go file!
	var goTab *buffer
	app.WaitUntil(3*time.Second, func() bool {
		var matched bool
		readOnEngine(app, func() {
			t := wb.active.Get()
			if t != nil && t.path.Get() == "service.go" {
				goTab = t
				matched = true
			}
		})
		return matched
	})
	app.Post(func() {
		goTab.ref.Focus()
		goTab.ref.SetSelections([]baseeditor.Selection{{Anchor: baseeditor.Position{Line: 14, Column: 0}, Head: baseeditor.Position{Line: 14, Column: 0}}})
	})
	app.Settle()

	const steps = 30
	handlerSamples := make([]time.Duration, 0, steps)
	for i := range steps {
		cmd := baseeditor.MoveDown
		if i >= 20 {
			cmd = baseeditor.MoveUp
		}
		var hDur time.Duration
		app.Post(func() {
			start := time.Now()
			goTab.ref.Run(cmd)
			hDur = time.Since(start)
		})
		app.Settle()
		handlerSamples = append(handlerSamples, hDur)
	}
	slices.Sort(handlerSamples)
	var hSum time.Duration
	for _, d := range handlerSamples {
		hSum += d
	}
	hAvg := hSum / time.Duration(len(handlerSamples))
	perfSummary := fmt.Sprintf("MACOS_CURSOR_PERF lines=%d steps=%d handler(avg=%v p50=%v p95=%v max=%v)",
		strings.Count(goSource, "\n")+1, steps, hAvg,
		percentileDuration(handlerSamples, 0.50),
		percentileDuration(handlerSamples, 0.95),
		handlerSamples[len(handlerSamples)-1])
	t.Log(perfSummary)
	if hAvg > 5*time.Millisecond {
		t.Fatalf("macOS UI-thread cursor handler too slow: avg=%v (want <= 5ms)", hAvg)
	}

	// 2. Scroll down to ~line 400 in the 1,000+ line Go file and verify ZERO white unhighlighted lines!
	srcLines := strings.Split(goSource, "\n")
	scrollTargetLine := 400
	scrollMarker := ""
	for l := 395; l < min(430, len(srcLines)); l++ {
		if idx := strings.Index(srcLines[l], ") HandleRequest"); idx >= 0 {
			start := idx + 2
			end := start
			for end < len(srcLines[l]) && srcLines[l][end] != '(' {
				end++
			}
			scrollTargetLine = l
			scrollMarker = srcLines[l][start:end] + "("
			break
		}
	}
	if scrollMarker == "" {
		t.Fatal("could not find HandleRequest marker around line 400")
	}

	scrollStart := time.Now()
	app.Post(func() {
		goTab.ref.SetScrollOffset(core.Point{Y: core.Points((scrollTargetLine - 5) * codeLine)})
	})
	app.Settle()
	scrollElapsed := time.Since(scrollStart)

	app.WaitFor("id:editor-text >> text:"+scrollMarker, uiWait)
	plainDark := core.RGB(schemeColors["editorText"][1])
	// Assert multiple distinct syntax roles on the scrolled-down viewport are fully colored (ZERO white)!
	assertSpanStyle("Scrolled Go func decl", "id:editor-text >> text:"+scrollMarker, core.RGB(0x56a8f5), false)
	assertSpanStyle("Scrolled Go keyword", "id:editor-text >> text:return >> nth=0", core.RGB(0xcf8e6d), false)
	assertSpanStyle("Scrolled Go builtin", "id:editor-text >> text:append >> nth=0", core.RGB(0x8888c6), false)
	assertSpanStyle("Scrolled Go call", "id:editor-text >> text:Sprintf >> nth=0", core.RGB(0xbda77a), false)
	assertSpanStyle("Scrolled Go string", "id:editor-text >> text:invalid batch >> nth=0", core.RGB(0x6aab73), false)
	if c := app.SpanStyle("id:editor-text >> text:" + scrollMarker).Color; c == plainDark {
		t.Fatalf("scrolled line %d marker %q was white/unhighlighted (%#08x)", scrollTargetLine, scrollMarker, uint32(c))
	}
	scrollSummary := fmt.Sprintf("MACOS_SCROLL_PERF targetLine=%d marker=%s elapsed=%v vis=%d..%d",
		scrollTargetLine, scrollMarker, scrollElapsed, goTab.ref.VisibleRange().Start.Line, goTab.ref.VisibleRange().End.Line)
	t.Log(scrollSummary)
	if logPath := os.Getenv("NATIVEIDEA_MACOS_PERF_LOG"); logPath != "" {
		_ = os.WriteFile(logPath, []byte(perfSummary+"\n"+scrollSummary+"\n"), 0o644)
	}
	capturePNG("go-scrolled-dark.png")

	// Scroll back to top of service.go for Islands Light capture later.
	app.Post(func() { goTab.ref.SetScrollOffset(core.Point{Y: 0}) })
	app.Settle()

	// 3. Islands Dark: Python
	app.DoublePress("id:folder-entries >> text:engine.py")
	app.WaitFor("id:editor-text >> text:class QueryEngine", uiWait)
	if app.Exists("id:notifications.dismiss") {
		app.Press("id:notifications.dismiss")
		app.Settle()
	}

	assertSpanStyle("Python Dark constant (italic)", "id:editor-text >> text:DEFAULT_TIMEOUT >> nth=0", core.RGB(0xc77dbb), true)
	assertSpanStyle("Python Dark decorator", "id:editor-text >> text:@dataclass", core.RGB(0xb3ae60), false)
	assertSpanStyle("Python Dark class", "id:editor-text >> text:QueryResult:", core.RGB(0xbcbec4), false)
	assertSpanStyle("Python Dark docstring (italic)", "id:editor-text >> text:Structured response", core.RGB(0x5f826b), true)
	assertSpanStyle("Python Dark dunder", "id:editor-text >> text:__init__", core.RGB(0xb200b2), false)
	assertSpanStyle("Python Dark self", "id:editor-text >> text:self, endpoint", core.RGB(0x94558d), false)
	assertSpanStyle("Python Dark keyword arg", "id:editor-text >> text:status=200", core.RGB(0xaa4926), false)
	assertSpanStyle("Python Dark f-string", "id:editor-text >> text:?q=", core.RGB(0xa5c261), false)
	assertSpanStyle("Python Dark builtin", "id:editor-text >> text:int = 30", core.RGB(0x8888c6), false)
	assertSpanStyle("Python Dark def", "id:editor-text >> text:execute_query(", core.RGB(0x56a8f5), false)
	capturePNG("python-dark.png")

	// 4. Islands Light: Python
	app.Post(func() { wb.appearance.Set(islandsLight) })
	app.Settle()
	assertSpanStyle("Python Light constant (italic)", "id:editor-text >> text:DEFAULT_TIMEOUT >> nth=0", core.RGB(0x871094), true)
	assertSpanStyle("Python Light decorator", "id:editor-text >> text:@dataclass", core.RGB(0x9e880d), false)
	assertSpanStyle("Python Light self", "id:editor-text >> text:self, endpoint", core.RGB(0x94558d), false)
	assertSpanStyle("Python Light dunder", "id:editor-text >> text:__init__", core.RGB(0xb200b2), false)
	assertSpanStyle("Python Light keyword arg", "id:editor-text >> text:status=200", core.RGB(0x660099), false)
	assertSpanStyle("Python Light builtin", "id:editor-text >> text:int = 30", core.RGB(0x000080), false)
	assertSpanStyle("Python Light docstring (italic)", "id:editor-text >> text:Structured response", core.RGB(0x067d17), true)
	capturePNG("python-light.png")

	// 5. Islands Light: Go
	app.Press("role:tab service.go")
	app.WaitFor("id:editor-text >> text:package gateway", uiWait)
	assertSpanStyle("Go Light keyword", "id:editor-text >> text:package", core.RGB(0x0033b3), false)
	assertSpanStyle("Go Light package", "id:editor-text >> text:gateway", core.RGB(0x526a25), false)
	assertSpanStyle("Go Light constant (italic)", "id:editor-text >> text:DefaultTimeout >> nth=0", core.RGB(0x871094), true)
	assertSpanStyle("Go Light type", "id:editor-text >> text:Service struct", core.RGB(0x007083), false)
	assertSpanStyle("Go Light builtin type", "id:editor-text >> text:string >> nth=0", core.RGB(0x000080), false)
	assertSpanStyle("Go Light func decl", "id:editor-text >> text:NewService(", core.RGB(0x00627a), false)
	assertSpanStyle("Go Light func call", "id:editor-text >> text:Printf", core.RGB(0x7d5d26), false)
	assertSpanStyle("Go Light struct field", "id:editor-text >> text:Timeout:", core.RGB(0x871094), false)
	assertSpanStyle("Go Light line comment (italic)", "id:editor-text >> text:local initialization", core.RGB(0x8c8c8c), true)
	capturePNG("go-light.png")
}
