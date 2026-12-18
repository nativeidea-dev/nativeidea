package workbench

import (
	"context"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/core"
)

func TestEditorLanguageColorsAndTypography(t *testing.T) {
	paletteFor := func(themeIdx int) map[string]core.Color {
		out := make(map[string]core.Color, len(schemeColors))
		for k, v := range schemeColors {
			out[k] = core.RGB(v[themeIdx])
		}
		return out
	}

	t.Run("Go", func(t *testing.T) {
		const src = `package service

import (
	"context"
	"fmt"
	"time"
)

const (
	DefaultTimeout = 30 * time.Second
	MaxRetries     = 3
)

// Service manages backend workers.
type Service struct {
	Name    string
	Timeout time.Duration
}

// NewService constructs a Service.
func NewService(name string) *Service {
	return &Service{Name: name, Timeout: DefaultTimeout}
}

func (s *Service) Start(ctx context.Context) error {
	// local note
	fmt.Printf("starting %s (retries=%d)\n", s.Name, MaxRetries)
	_ = len(s.Name)
	return ctx.Err()
}
`
		fullLines := lexEditorSyntax(context.Background(), chroma.Coalesce(lexers.Get("go")), src, "go")
		fastLines := lexGoSyntaxFast(src, goLexStateNormal)

		checks := []struct {
			marker string
			role   string
		}{
			{"package", "syntaxKeyword"},
			{"service", "syntaxPackage"},
			{"DefaultTimeout =", "syntaxConstant"},
			{"MaxRetries     =", "syntaxConstant"},
			{"DefaultTimeout}", "syntaxConstant"},
			{"MaxRetries)", "syntaxConstant"},
			{"Service manages", "syntaxDocComment"},
			{"Service struct", "syntaxType"},
			{"Name    string", "syntaxProperty"},
			{"string", "syntaxBuiltinType"},
			{"time.Duration", "syntaxPackage"},
			{"Duration", "syntaxType"},
			{"NewService(", "syntaxFunction"},
			{"fmt.Printf", "syntaxPackage"},
			{"Printf", "syntaxFunctionCall"},
			{"%s", "syntaxEscape"},
			{"%d", "syntaxEscape"},
			{"s.Name,", "syntaxProperty"},
			{"len(", "syntaxBuiltin"},
			{"local note", "syntaxComment"},
		}
		for _, pair := range []struct {
			name  string
			lines [][]editorSyntaxSpan
		}{
			{"full", fullLines},
			{"fast", fastLines},
		} {
			for _, tc := range checks {
				off := strings.Index(src, tc.marker)
				if off < 0 {
					t.Fatalf("marker %q not found in Go source", tc.marker)
				}
				if strings.HasPrefix(tc.marker, "s.Name") {
					off += 2
				}
				line := strings.Count(src[:off], "\n")
				col := off - (strings.LastIndex(src[:off], "\n") + 1)
				var gotRole string
				for _, sp := range pair.lines[line] {
					if col >= sp.start && col < sp.end {
						gotRole = sp.role
					}
				}
				if gotRole != tc.role {
					t.Errorf("Go[%s]: marker %q role = %q, want %q (spans=%+v)", pair.name, tc.marker, gotRole, tc.role, pair.lines[line])
				}
			}
		}

		// Verify exact Go palette tokens across all 5 schemes:
		// Islands Light [0], Islands Dark [1], High Contrast [2], Solarized Light [3], Solarized Dark [4].
		wantGoPkg := [5]uint32{0x526a25, 0xa9bb75, 0xc7db96, 0x586600, 0x859900}
		wantGoType := [5]uint32{0x007083, 0x6bb7c8, 0x6ddef3, 0x006d66, 0x2aa198}
		wantGoCall := [5]uint32{0x7d5d26, 0xbda77a, 0xebbe83, 0x805f00, 0xb58900}
		wantBuiltin := [5]uint32{0x000080, 0x8888c6, 0xb0b0f0, 0x2aa198, 0x2aa198}
		wantConst := [5]uint32{0x871094, 0xc77dbb, 0xe0a0d6, 0x2aa198, 0x2aa198}
		for idx := range 5 {
			p := paletteFor(idx)
			if st := resolveEditorSyntaxStyle(p, "go", editorSyntaxSpan{role: "syntaxPackage"}, idx, false, importedEditorScheme{}); st.Color != core.RGB(wantGoPkg[idx]) {
				t.Errorf("Go package[%d] = %#06x, want %#06x", idx, uint32(st.Color)>>8, wantGoPkg[idx])
			}
			if st := resolveEditorSyntaxStyle(p, "go", editorSyntaxSpan{role: "syntaxType"}, idx, false, importedEditorScheme{}); st.Color != core.RGB(wantGoType[idx]) {
				t.Errorf("Go type[%d] = %#06x, want %#06x", idx, uint32(st.Color)>>8, wantGoType[idx])
			}
			if st := resolveEditorSyntaxStyle(p, "go", editorSyntaxSpan{role: "syntaxFunctionCall"}, idx, false, importedEditorScheme{}); st.Color != core.RGB(wantGoCall[idx]) {
				t.Errorf("Go call[%d] = %#06x, want %#06x", idx, uint32(st.Color)>>8, wantGoCall[idx])
			}
			if st := resolveEditorSyntaxStyle(p, "go", editorSyntaxSpan{role: "syntaxBuiltinType"}, idx, false, importedEditorScheme{}); st.Color != core.RGB(wantBuiltin[idx]) {
				t.Errorf("Go builtin type[%d] = %#06x, want %#06x", idx, uint32(st.Color)>>8, wantBuiltin[idx])
			}
			cst := resolveEditorSyntaxStyle(p, "go", editorSyntaxSpan{role: "syntaxConstant"}, idx, false, importedEditorScheme{})
			if cst.Color != core.RGB(wantConst[idx]) || cst.FontStyle != core.FontStyleItalic {
				t.Errorf("Go constant[%d] = (color=%#06x, style=%v), want (%#06x, italic)", idx, uint32(cst.Color)>>8, cst.FontStyle, wantConst[idx])
			}
		}
	})

	t.Run("Python", func(t *testing.T) {
		const src = `from dataclasses import dataclass
from typing import Dict, Optional

DEFAULT_TIMEOUT: int = 30
RAW_HEADER: bytes = b"ok"

@dataclass
class QueryResult:
    """Structured response returned by QueryEngine.
    :param status: HTTP status code
    """
    status: int
    payload: str

class QueryEngine:
    def __init__(self, endpoint: str, timeout: int = DEFAULT_TIMEOUT) -> None:
        self.endpoint = endpoint
        self._cache: Dict[str, QueryResult] = {}

    @classmethod
    def from_url(cls, url: str) -> "QueryEngine":
        return cls(endpoint=url, timeout=15)

    @property
    def cache_size(self) -> int:
        return len(self._cache)

    def execute_query(self, query: str, limit: int = 25) -> Optional[QueryResult]:
        """Execute a query and cache the response."""
        if len(query) == 0:
            return None
        _ = self.cache_size
        return QueryResult(status=200, payload=f"{self.endpoint}?q={query}&n={limit}")
`
		lines := lexEditorSyntax(context.Background(), chroma.Coalesce(lexers.Get("python")), src, "python")
		checkAt := func(needle, sub, wantRole string, wantItalic bool) {
			t.Helper()
			off := strings.Index(src, needle)
			if off < 0 {
				t.Fatalf("needle %q not found", needle)
			}
			if sub != "" {
				rel := strings.Index(needle, sub)
				if rel < 0 {
					t.Fatalf("sub %q not in needle %q", sub, needle)
				}
				off += rel
			}
			line := strings.Count(src[:off], "\n")
			col := off - (strings.LastIndex(src[:off], "\n") + 1)
			var got editorSyntaxSpan
			found := false
			for _, sp := range lines[line] {
				if col >= sp.start && col < sp.end {
					got, found = sp, true
				}
			}
			if !found || got.role != wantRole || (wantItalic && !got.italic) {
				t.Errorf("Python %q/%q -> got=%+v (found=%v), want role=%q italic=%v (line spans=%+v)",
					needle, sub, got, found, wantRole, wantItalic, lines[line])
			}
		}

		checkAt("@dataclass", "@dataclass", "syntaxDecorator", false)
		checkAt("@classmethod", "@classmethod", "syntaxDecorator", false)
		checkAt("class QueryResult:", "QueryResult", "syntaxType", false)
		checkAt(`"""Structured response`, "Structured", "syntaxDocstring", true)
		checkAt(":param status:", "param", "syntaxDocTag", false)
		checkAt(":param status:", "status", "syntaxDocTagValue", false)
		checkAt("def __init__", "__init__", "syntaxMagic", false)
		checkAt("(self, endpoint", "self", "syntaxSelf", false)
		checkAt("(cls, url", "cls", "syntaxSelf", false)
		checkAt("Optional[QueryResult]", "QueryResult", "syntaxType", false)
		checkAt("len(query)", "len", "syntaxBuiltin", false)
		checkAt("DEFAULT_TIMEOUT: int", "DEFAULT_TIMEOUT", "syntaxConstant", true)
		checkAt(`b"ok"`, "ok", "syntaxPythonBytes", false)
		checkAt(`f"{self.endpoint}?q={query}&n={limit}"`, "?q=", "syntaxPythonFString", false)
		checkAt("self.endpoint = endpoint", "endpoint", "syntaxVariable", false)
		checkAt("_ = self.cache_size", "cache_size", "syntaxProperty", false)
		checkAt("endpoint=url, timeout=15", "endpoint", "syntaxKeywordArg", false)
		checkAt("endpoint=url, timeout=15", "timeout", "syntaxKeywordArg", false)
		checkAt("QueryResult(status=200, payload=", "status", "syntaxKeywordArg", false)
		checkAt("QueryResult(status=200, payload=", "payload", "syntaxKeywordArg", false)
		checkAt("def execute_query", "execute_query", "syntaxFunction", false)

		darkP := paletteFor(1)
		lightP := paletteFor(0)
		// Islands Dark Python exact hex + style checks
		if st := resolveEditorSyntaxStyle(darkP, "python", editorSyntaxSpan{role: "syntaxSelf"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0x94558d) {
			t.Errorf("Python Dark self = %#06x, want #94558d", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "python", editorSyntaxSpan{role: "syntaxDecorator"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xb3ae60) {
			t.Errorf("Python Dark decorator = %#06x, want #b3ae60", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "python", editorSyntaxSpan{role: "syntaxMagic"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xb200b2) {
			t.Errorf("Python Dark predefined = %#06x, want #b200b2", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "python", editorSyntaxSpan{role: "syntaxKeywordArg"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xaa4926) {
			t.Errorf("Python Dark keyword arg = %#06x, want #aa4926", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "python", editorSyntaxSpan{role: "syntaxPythonFString"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xa5c261) {
			t.Errorf("Python Dark f-string = %#06x, want #a5c261", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "python", editorSyntaxSpan{role: "syntaxDocstring"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0x5f826b) || st.FontStyle != core.FontStyleItalic {
			t.Errorf("Python Dark docstring = %+v, want #5f826b italic", st)
		}
		if st := resolveEditorSyntaxStyle(darkP, "python", editorSyntaxSpan{role: "syntaxType"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xbcbec4) {
			t.Errorf("Python Dark class = %#06x, want #bcbec4", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "python", editorSyntaxSpan{role: "syntaxConstant"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xc77dbb) || st.FontStyle != core.FontStyleItalic {
			t.Errorf("Python Dark constant = %+v, want #c77dbb italic", st)
		}
		// Islands Light Python exact hex + style checks
		if st := resolveEditorSyntaxStyle(lightP, "python", editorSyntaxSpan{role: "syntaxKeywordArg"}, 0, false, importedEditorScheme{}); st.Color != core.RGB(0x660099) {
			t.Errorf("Python Light keyword arg = %#06x, want #660099", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(lightP, "python", editorSyntaxSpan{role: "syntaxBuiltin"}, 0, false, importedEditorScheme{}); st.Color != core.RGB(0x000080) {
			t.Errorf("Python Light builtin = %#06x, want #000080", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(lightP, "python", editorSyntaxSpan{role: "syntaxDocstring"}, 0, false, importedEditorScheme{}); st.Color != core.RGB(0x067d17) || st.FontStyle != core.FontStyleItalic {
			t.Errorf("Python Light docstring = %+v, want #067d17 italic", st)
		}
		if st := resolveEditorSyntaxStyle(lightP, "python", editorSyntaxSpan{role: "syntaxType"}, 0, false, importedEditorScheme{}); st.Color != core.RGB(0x000000) {
			t.Errorf("Python Light class = %#06x, want #000000", uint32(st.Color)>>8)
		}
	})

	t.Run("Java", func(t *testing.T) {
		const src = `package com.example;

/**
 * Coordinates requests.
 * @param id request identifier
 * @return response <code>body</code>
 */
@Service
public class OrderController {
    private static final int MAX_LIMIT = 50;
    private static int activeCount = 0;
    private final String prefix;

    public static int count() {
        return activeCount;
    }

    @Override
    public String handle(String id) {
        return this.prefix + MAX_LIMIT;
    }
}
`
		lines := lexEditorSyntax(context.Background(), chroma.Coalesce(lexers.Get("java")), src, "java")
		tag := requireEditorSyntaxSpan(t, src, lines, "@param")
		if tag.role != "syntaxDocTag" || tag.bold || tag.italic {
			t.Fatalf("Java Javadoc @param = %+v, want syntaxDocTag normal (non-bold, non-italic)", tag)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "id request"); got.role != "syntaxDocTagValue" {
			t.Fatalf("Java Javadoc @param value = %+v, want syntaxDocTagValue", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "<code>"); got.role != "syntaxDocMarkup" {
			t.Fatalf("Java Javadoc <code> = %+v, want syntaxDocMarkup", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "MAX_LIMIT"); got.role != "syntaxConstant" || !got.italic {
			t.Fatalf("Java static final MAX_LIMIT = %+v, want italic syntaxConstant", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "activeCount"); got.role != "syntaxStaticField" || !got.italic {
			t.Fatalf("Java static field activeCount = %+v, want italic syntaxStaticField", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "prefix"); got.role != "syntaxProperty" {
			t.Fatalf("Java field prefix = %+v, want syntaxProperty", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "@Service"); got.role != "syntaxDecorator" {
			t.Fatalf("Java annotation @Service = %+v, want syntaxDecorator", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "this"); got.role != "syntaxKeyword" {
			t.Fatalf("Java this = %+v, want syntaxKeyword", got)
		}
		// Check Light Javadoc tag underline & markup green background
		lightP := paletteFor(0)
		tagStyle := resolveEditorSyntaxStyle(lightP, "java", tag, 0, false, importedEditorScheme{})
		if tagStyle.Color != core.RGB(0x8c8c8c) || tagStyle.FontStyle != core.FontStyleNormal || tagStyle.TextDecoration != core.TextDecorationUnderline || tagStyle.TextDecorationColor != core.RGB(0x999999) {
			t.Errorf("Java Light Javadoc tag style = %+v, want #8c8c8c normal underline #999999", tagStyle)
		}
		markupStyle := resolveEditorSyntaxStyle(lightP, "java", editorSyntaxSpan{role: "syntaxDocMarkup"}, 0, false, importedEditorScheme{})
		if markupStyle.Background != core.RGB(0xe2ffe2) {
			t.Errorf("Java Light Javadoc markup bg = %#06x, want #e2ffe2", uint32(markupStyle.Background)>>8)
		}
	})

	t.Run("TypeScript", func(t *testing.T) {
		const src = `const MAX_ITEMS = 10;

export interface DashboardItem {
  id: string;
  score: number;
}

export function selectTop(items: DashboardItem[]): Promise<DashboardItem> {
  return Promise.resolve({ id: items[0].id, score: items[0].score });
}
`
		lines := lexEditorSyntax(context.Background(), chroma.Coalesce(lexers.Get("typescript")), src, "typescript")
		if got := requireEditorSyntaxSpan(t, src, lines, "MAX_ITEMS"); got.role != "syntaxConstant" || !got.italic {
			t.Fatalf("TS const MAX_ITEMS = %+v, want italic syntaxConstant", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "DashboardItem"); got.role != "syntaxType" {
			t.Fatalf("TS interface DashboardItem = %+v, want syntaxType", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "string"); got.role != "syntaxType" {
			t.Fatalf("TS primitive string = %+v, want syntaxType", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "Promise<"); got.role != "syntaxBuiltinType" {
			t.Fatalf("TS stdlib Promise = %+v, want syntaxBuiltinType", got)
		}
		darkP := paletteFor(1)
		if st := resolveEditorSyntaxStyle(darkP, "typescript", editorSyntaxSpan{role: "syntaxType"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xbcbec4) {
			t.Errorf("TS Dark type = %#06x, want #bcbec4", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "typescript", editorSyntaxSpan{role: "syntaxAttribute"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xbcbec4) {
			t.Errorf("TS Dark JSX attribute = %#06x, want #bcbec4", uint32(st.Color)>>8)
		}
	})

	t.Run("Rust", func(t *testing.T) {
		const src = `const MAX_DEPTH: usize = 8;

#[derive(Debug, Clone)]
pub struct Token<'a> {
    pub lexeme: &'a str,
}

pub fn show<'a>(tok: &'a Token<'a>) {
    println!("{}", tok.lexeme);
}
`
		lines := lexEditorSyntax(context.Background(), chroma.Coalesce(lexers.Get("rust")), src, "rust")
		if got := requireEditorSyntaxSpan(t, src, lines, "MAX_DEPTH"); got.role != "syntaxConstant" || !got.italic {
			t.Fatalf("Rust const MAX_DEPTH = %+v, want italic syntaxConstant", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "'a"); got.role != "syntaxLifetime" {
			t.Fatalf("Rust lifetime 'a = %+v, want syntaxLifetime", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "println!"); got.role != "syntaxMacro" {
			t.Fatalf("Rust macro println! = %+v, want syntaxMacro", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "#[derive(Debug, Clone)]"); got.role != "syntaxDecorator" {
			t.Fatalf("Rust attribute = %+v, want syntaxDecorator", got)
		}
		darkP := paletteFor(1)
		for _, roleName := range []string{"syntaxLifetime", "syntaxMacro", "syntaxDecorator"} {
			if st := resolveEditorSyntaxStyle(darkP, "rust", editorSyntaxSpan{role: roleName}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xb3ae60) {
				t.Errorf("Rust Dark %s = %#06x, want #b3ae60", roleName, uint32(st.Color)>>8)
			}
		}
	})

	t.Run("CPP", func(t *testing.T) {
		const src = `#include <vector>
#define MAX_ITEMS 64

struct Engine {
    int count;
};

int run() {
    std::vector<Engine> items;
    return MAX_ITEMS;
}
`
		lines := lexEditorSyntax(context.Background(), chroma.Coalesce(lexers.Get("cpp")), src, "cpp")
		if got := requireEditorSyntaxSpan(t, src, lines, "#include"); got.role != "syntaxPreprocessor" {
			t.Fatalf("C++ #include = %+v, want syntaxPreprocessor", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "MAX_ITEMS"); got.role != "syntaxMacro" {
			t.Fatalf("C++ macro MAX_ITEMS = %+v, want syntaxMacro", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "std"); got.role != "syntaxPackage" {
			t.Fatalf("C++ namespace std = %+v, want syntaxPackage", got)
		}
		if got := requireEditorSyntaxSpan(t, src, lines, "Engine"); got.role != "syntaxType" {
			t.Fatalf("C++ struct Engine = %+v, want syntaxType", got)
		}
		darkP := paletteFor(1)
		if st := resolveEditorSyntaxStyle(darkP, "cpp", editorSyntaxSpan{role: "syntaxPreprocessor"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xcf8e6d) {
			t.Errorf("C++ Dark preprocessor = %#06x, want #cf8e6d", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "cpp", editorSyntaxSpan{role: "syntaxMacro"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xb3ae60) {
			t.Errorf("C++ Dark macro = %#06x, want #b3ae60", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "cpp", editorSyntaxSpan{role: "syntaxPackage"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xbcbec4) {
			t.Errorf("C++ Dark namespace = %#06x, want #bcbec4", uint32(st.Color)>>8)
		}
	})

	t.Run("PHPAndShellAndCommentsTypography", func(t *testing.T) {
		darkP := paletteFor(1)
		lightP := paletteFor(0)
		solDarkP := paletteFor(4)
		// PHP overrides variable -> property (#c77dbb) and call -> function (#56a8f5)
		if st := resolveEditorSyntaxStyle(darkP, "php", editorSyntaxSpan{role: "syntaxVariable"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xc77dbb) {
			t.Errorf("PHP Dark variable = %#06x, want #c77dbb", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(darkP, "php", editorSyntaxSpan{role: "syntaxFunctionCall"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0x56a8f5) {
			t.Errorf("PHP Dark function call = %#06x, want #56a8f5", uint32(st.Color)>>8)
		}
		// Shell command color
		if st := resolveEditorSyntaxStyle(darkP, "shell", editorSyntaxSpan{role: "syntaxShellCommand"}, 1, false, importedEditorScheme{}); st.Color != core.RGB(0xc57633) {
			t.Errorf("Shell Dark command = %#06x, want #c57633", uint32(st.Color)>>8)
		}
		if st := resolveEditorSyntaxStyle(lightP, "shell", editorSyntaxSpan{role: "syntaxShellCommand"}, 0, false, importedEditorScheme{}); st.Color != core.RGB(0x0073bf) {
			t.Errorf("Shell Light command = %#06x, want #0073bf", uint32(st.Color)>>8)
		}
		// Comments italic in Light & Solarized Dark, upright in Islands Dark & High Contrast
		if st := resolveEditorSyntaxStyle(lightP, "go", editorSyntaxSpan{role: "syntaxComment"}, 0, false, importedEditorScheme{}); st.FontStyle != core.FontStyleItalic {
			t.Errorf("Light comment FontStyle = %v, want italic", st.FontStyle)
		}
		if st := resolveEditorSyntaxStyle(darkP, "go", editorSyntaxSpan{role: "syntaxComment"}, 1, false, importedEditorScheme{}); st.FontStyle != 0 {
			t.Errorf("Dark comment FontStyle = %v, want upright", st.FontStyle)
		}
		if st := resolveEditorSyntaxStyle(solDarkP, "go", editorSyntaxSpan{role: "syntaxComment"}, 4, false, importedEditorScheme{}); st.FontStyle != core.FontStyleItalic {
			t.Errorf("Solarized Dark comment FontStyle = %v, want italic", st.FontStyle)
		}
	})
}

func TestCustomColorSchemeOverridesPerLanguageDefaults(t *testing.T) {
	xmlData := []byte(`<?xml version="1.0" encoding="UTF-8"?>
<scheme name="Custom Override" version="142" parent_scheme="Darcula">
  <attributes>
    <option name="GO_KEYWORD">
      <value>
        <option name="FOREGROUND" value="ff00aa"/>
        <option name="FONT_TYPE" value="1"/>
      </value>
    </option>
    <option name="PYTHON_DECORATOR">
      <value>
        <option name="FOREGROUND" value="00ffcc"/>
      </value>
    </option>
    <option name="DEFAULT_CONSTANT">
      <value>
        <option name="FONT_TYPE" value="0"/>
      </value>
    </option>
  </attributes>
</scheme>`)
	_, scheme, _, err := parseIdeaEditorScheme(xmlData, "Custom")
	if err != nil {
		t.Fatalf("parseIdeaEditorScheme: %v", err)
	}
	goAttr, ok := editorSchemeAttributeFor(scheme, "syntaxKeyword", "go")
	if !ok || !goAttr.HasForeground || goAttr.Foreground != core.RGB(0xff00aa) {
		t.Fatalf("expected custom GO_KEYWORD override #ff00aa, got %+v (ok=%v)", goAttr, ok)
	}
	pyAttr, ok := editorSchemeAttributeFor(scheme, "syntaxDecorator", "python")
	if !ok || !pyAttr.HasForeground || pyAttr.Foreground != core.RGB(0x00ffcc) {
		t.Fatalf("expected custom PYTHON_DECORATOR override #00ffcc, got %+v (ok=%v)", pyAttr, ok)
	}
	// Verify FONT_TYPE=0 on DEFAULT_CONSTANT resets italic back to upright.
	darkColors := make(map[string]core.Color, len(schemeColors))
	for k, v := range schemeColors {
		darkColors[k] = core.RGB(v[1])
	}
	st := resolveEditorSyntaxStyle(darkColors, "go", editorSyntaxSpan{role: "syntaxConstant"}, 1, true, scheme)
	if st.FontStyle != core.FontStyleNormal {
		t.Fatalf("custom FONT_TYPE=0 on DEFAULT_CONSTANT FontStyle = %v, want FontStyleNormal", st.FontStyle)
	}
}
