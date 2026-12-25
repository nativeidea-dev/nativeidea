package workbench

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestLexGoSyntaxFastAccuracyAndMultiline(t *testing.T) {
	src := strings.Join([]string{
		"package demo",
		"",
		"/* block",
		"   comment */",
		"// ComputeValue computes a formatted value.",
		"func (s *Service) ComputeValue(cx *core.Scope, n int) string {",
		"\tif s.Active && n != 0 {",
		"\t\tmsg := `raw",
		"multiline`",
		"\t\t_ = msg",
		"\t\treturn fmt.Sprintf(\"hello %s\\n\", \"world\")",
		"\t}",
		"\treturn string(rune(len(\"ok\")))",
		"}",
	}, "\n")

	idx := buildSyntaxLineIndex(src, true)
	if idx.goStateAt(0) != goLexStateNormal {
		t.Fatalf("line 0 state = %d, want normal", idx.goStateAt(0))
	}
	if idx.goStateAt(3) != goLexStateBlockComment {
		t.Fatalf("line 3 state = %d, want block comment", idx.goStateAt(3))
	}
	if idx.goStateAt(4) != goLexStateNormal {
		t.Fatalf("line 4 state = %d, want normal", idx.goStateAt(4))
	}
	if idx.goStateAt(8) != goLexStateRawString {
		t.Fatalf("line 8 state = %d, want raw string", idx.goStateAt(8))
	}
	if idx.goStateAt(9) != goLexStateNormal {
		t.Fatalf("line 9 state = %d, want normal", idx.goStateAt(9))
	}

	// Lex full snippet and verify GoLand roles.
	full := lexGoSyntaxFast(src, goLexStateNormal)
	checks := []struct {
		marker string
		want   string
	}{
		{"package", "syntaxKeyword"},
		{"demo", "syntaxPackage"},
		{"ComputeValue computes", "syntaxDocComment"},
		{"func", "syntaxKeyword"},
		{"Service", "syntaxType"},
		{"ComputeValue(", "syntaxFunction"},
		{"core", "syntaxPackage"},
		{"Scope", "syntaxType"},
		{"int", "syntaxBuiltinType"},
		{"string {", "syntaxBuiltinType"},
		{"Active", "syntaxProperty"},
		{"fmt", "syntaxPackage"},
		{"Sprintf", "syntaxFunctionCall"},
		{"%s", "syntaxEscape"},
		{"\\n", "syntaxEscape"},
		{"len(", "syntaxBuiltin"},
	}
	for _, tc := range checks {
		span := requireEditorSyntaxSpan(t, src, full, tc.marker)
		if span.role != tc.want {
			t.Errorf("lexGoSyntaxFast(%q) role = %q, want %q", tc.marker, span.role, tc.want)
		}
	}

	// Lex a slice starting mid-raw-string (line 8..13) using entry state.
	slice, ok := idx.slice(src, 8, 14)
	if !ok {
		t.Fatal("failed to slice lines 8..14")
	}
	partial := lexGoSyntaxFast(slice, idx.goStateAt(8))
	if len(partial) == 0 || len(partial[0]) == 0 || partial[0][0].role != "syntaxString" {
		t.Fatalf("mid-raw-string line 0 spans = %+v, want syntaxString", partial[0])
	}
	// Verify line 10 (index 2 in slice) still colors fmt.Sprintf properly.
	if sp, ok := editorSyntaxSpanAt(slice, partial, "Sprintf"); !ok || sp.role != "syntaxFunctionCall" {
		t.Fatalf("mid-slice Sprintf span = %+v (ok=%v), want syntaxFunctionCall", sp, ok)
	}
}

func TestCatalogGenContinuousThumbDragImmediateColorsInGitRepo(t *testing.T) {
	root, files := setupCatalogGenFixture(t)
	initGitFixture(t, root)
	execGit(t, root, "add", ".")
	execGit(t, root, "-c", "user.name=Test Author", "commit", "-qm", "Initial")

	var wb *workbench
	app := startLocalProjectWithWorkbench(t, root, func(w *workbench) { wb = w }, nsgotest.Size(1280, 820))
	app.WaitFor("id:folder-entries >> text:DESIGN.md", 10*time.Second)

	for _, rel := range files {
		if filepath.Base(rel) != "catalog_gen.go" {
			continue
		}
		path := rel
		app.Post(func() { wb.openFile(wb.project.Get().root, path, false) })
		app.WaitUntil(15*time.Second, func() bool {
			b := wb.active.Get()
			return b != nil && filepath.ToSlash(b.path.Get()) == path
		})
		app.Settle()
	}
	catTab := wb.active.Get()

	// Advance timers so any background blame/code-vision hooks would fire if not gated.
	app.Advance(600 * time.Millisecond)
	app.Settle()
	if app.Exists("id:editor-code-vision-top") {
		t.Fatal("large catalog_gen.go unexpectedly mounted top Code Vision block decorations")
	}

	totalLines := strings.Count(catTab.text, "\n") + 1
	_, lineHeight := editorFontLayout(wb.currentEditorFont.Get(), catTab.fontZoom)
	scrollBounds := app.Find("id:editor-scroll").Bounds()
	textBounds := app.Find("id:editor-text").Bounds()
	contentH := min(textBounds.Size.Height, core.Points(totalLines)*lineHeight)
	maxScrollY := max(core.Points(0), contentH-scrollBounds.Size.Height*2)

	plainLight := core.RGB(schemeColors["editorText"][0])
	keywordLight := core.RGB(languageSyntaxPalettes["go"]["syntaxKeyword"].colors[0])
	lines := strings.Split(catTab.text, "\n")

	// Continuous rapid scrollbar-thumb drag sweep across the entire 67k-line file.
	// Assert at EVERY stop WITHOUT sleeping or WaitUntil:
	//  1. Zero blank/empty viewports
	//  2. Immediate GoLand syntax colors on frame 0!
	fracs := []float64{0.05, 0.12, 0.19, 0.28, 0.38, 0.50, 0.62, 0.74, 0.85, 0.92, 0.96, 0.52, 0.19}
	var samples []time.Duration
	checkedColors := 0
	for i, frac := range fracs {
		y := core.Points(float64(maxScrollY) * frac)
		start := time.Now()
		app.ScrollTo("id:editor-scroll", core.Point{Y: y})
		samples = append(samples, time.Since(start))

		vis := catTab.ref.VisibleRange()
		if vis.End.Line <= vis.Start.Line+5 {
			t.Fatalf("step %d (%.0f%%): blank/narrow visible range %+v", i, frac*100, vis)
		}
		// Verify immediate frame-0 syntax coloring on visible keywords (func / if / return) or strings.
		hasKeyword := false
		for l := vis.Start.Line; l <= vis.End.Line && l < len(lines); l++ {
			trimmed := strings.TrimSpace(lines[l])
			if strings.HasPrefix(trimmed, "func ") || strings.HasPrefix(trimmed, "if ") || strings.HasPrefix(trimmed, "return ") {
				hasKeyword = true
				break
			}
		}
		if hasKeyword {
			var got core.Color
			for _, kw := range []string{"func", "if", "return"} {
				sel := "id:editor-text >> text:" + kw + " >> nth=0"
				if app.Exists(sel) {
					got = app.SpanStyle(sel).Color
					break
				}
			}
			if got == 0 || got == plainLight {
				t.Fatalf("step %d (%.0f%%, lines %d..%d): keyword rendered uncolored on frame 0 (color=%#06x, plain=%#06x, want=%#06x)",
					i, frac*100, vis.Start.Line, vis.End.Line, got, plainLight, keywordLight)
			}
			checkedColors++
		}
	}
	if checkedColors < 6 {
		t.Fatalf("expected to verify immediate syntax colors at >=6 stops, verified %d", checkedColors)
	}
	avg, p50, p95, mx := summarizeDurations(samples)
	t.Logf("GIT_REPO_CATALOG_AFTER steps=%d checkedColors=%d avg=%v p50=%v p95=%v max=%v",
		len(samples), checkedColors, avg, p50, p95, mx)
	if !raceDetectorEnabled && p95 > 40*time.Millisecond {
		t.Errorf("git-repo catalog_gen.go scroll p95 = %v, want <= 40ms", p95)
	}
}

func TestCatalogGenFastLexLatency(t *testing.T) {
	repo := repoRootForBench(t)
	raw, err := os.ReadFile(filepath.Join(repo, "locales", "catalog_gen.go"))
	if err != nil {
		t.Fatal(err)
	}
	src := string(raw)
	tIdx := time.Now()
	idx := buildSyntaxLineIndex(src, true)
	dIdx := time.Since(tIdx)

	slice128, ok := idx.slice(src, 34000, 34128)
	if !ok {
		t.Fatal("slice failed")
	}
	tLex := time.Now()
	spans := lexGoSyntaxFast(slice128, idx.goStateAt(34000))
	dLex := time.Since(tLex)

	totalSpans := 0
	for _, row := range spans {
		totalSpans += len(row)
	}
	if totalSpans < 150 {
		t.Fatalf("expected >=150 syntax spans in 128 lines of catalog_gen.go, got %d", totalSpans)
	}
	t.Logf("FAST_GO_LEX index(3MB)=%v lex(128 lines, %d spans)=%v", dIdx, totalSpans, dLex)
	if !raceDetectorEnabled && dLex > 5*time.Millisecond {
		t.Errorf("lexGoSyntaxFast(128 lines) took %v, want < 5ms", dLex)
	}
}
