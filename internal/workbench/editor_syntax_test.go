package workbench

import (
	"context"
	"go/parser"
	"go/token"
	"strings"
	"testing"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
	"github.com/nativeidea-dev/nativeidea/internal/filetypes"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

func TestEditorSurfaceMatchesWorkbenchSurface(t *testing.T) {
	surfaces := schemeColors["surface"]
	editorSurfaces := schemeColors["editorSurface"]
	for index, surface := range surfaces {
		if editorSurface := editorSurfaces[index]; editorSurface != surface {
			t.Errorf("editor surface scheme %d = %#06x, want workbench surface %#06x", index, editorSurface, surface)
		}
	}
}

func TestEditorSyntaxRoles(t *testing.T) {
	tests := []struct {
		name        string
		kind        chroma.TokenType
		goSource    bool
		declaration bool
		want        string
	}{
		{name: "keyword literal", kind: chroma.KeywordConstant, want: "syntaxKeyword"},
		{name: "builtin type", kind: chroma.KeywordType, want: "syntaxBuiltin"},
		{name: "builtin name", kind: chroma.NameBuiltin, want: "syntaxBuiltin"},
		{name: "self parameter", kind: chroma.NameBuiltinPseudo, want: "syntaxSelf"},
		{name: "class name", kind: chroma.NameClass, want: "syntaxType"},
		{name: "namespace", kind: chroma.NameNamespace, want: "syntaxType"},
		{name: "exception name", kind: chroma.NameException, want: "syntaxType"},
		{name: "constant", kind: chroma.NameConstant, want: "syntaxConstant"},
		{name: "label constant", kind: chroma.NameLabel, want: "syntaxConstant"},
		{name: "entity reference", kind: chroma.NameEntity, want: "syntaxString"},
		{name: "class variable", kind: chroma.NameVariableClass, want: "syntaxProperty"},
		{name: "instance variable", kind: chroma.NameVariableInstance, want: "syntaxVariable"},
		{name: "string escape", kind: chroma.LiteralStringEscape, want: "syntaxEscape"},
		{name: "regular expression", kind: chroma.LiteralStringRegex, want: "syntaxRegexp"},
		{name: "function declaration", kind: chroma.NameFunction, goSource: true, declaration: true, want: "syntaxFunction"},
		{name: "Go function call", kind: chroma.NameFunction, goSource: true, want: "syntaxFunctionCall"},
		{name: "other function", kind: chroma.NameFunction, want: "syntaxFunction"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := syntaxRole(test.kind, test.goSource, test.declaration); got != test.want {
				t.Fatalf("syntax role = %q, want %q", got, test.want)
			}
		})
	}
}

func TestEditorSyntaxLanguageRoles(t *testing.T) {
	tests := []struct {
		name, language, source string
		checks                 []editorSyntaxExpectation
		plain                  []string
	}{
		{
			name:     "YAML",
			language: "yaml",
			source:   "name: demo\nenabled: true\nreplicas: 3\nversion: 0.1.0\nhot_reload: false\nmessage: \"😀 ready\"\n# note\n",
			checks: []editorSyntaxExpectation{
				{text: "name", role: "syntaxKeyword"},
				{text: "ready", role: "syntaxString"}, {text: "note", role: "syntaxComment"},
			},
			plain: []string{"demo", "true", "false", "3", "0.1.0"},
		},
		{
			name:     "JSON",
			language: "json",
			source:   "{\"name\": \"demo\", \"enabled\": true, \"replicas\": 3}\n",
			checks: []editorSyntaxExpectation{
				{text: "\"name\"", role: "syntaxProperty"}, {text: "\"demo\"", role: "syntaxString"},
				{text: "true", role: "syntaxKeyword"}, {text: "3", role: "syntaxNumber"},
			},
		},
		{
			name:     "TOML",
			language: "toml",
			source:   "name = \"demo\"\nenabled = true\ncreated = 2026-12-01T12:30:00Z\nreplicas = 47\n",
			checks: []editorSyntaxExpectation{
				{text: "name", role: "syntaxKeyword"}, {text: "demo", role: "syntaxString"},
				{text: "true", role: "syntaxKeyword"}, {text: "2026-12-01T12:30:00Z", role: "syntaxBuiltin"},
				{text: "47", role: "syntaxNumber"},
			},
		},
		{
			name:     "Markdown",
			language: "markdown",
			source:   "# Heading text\n\n<span class=\"tag-value\">markup</span> 😀 [label](https://example.test/path) <https://standalone.example> **bold** *italic* `inline` `<code>` ~~strike~~\n\n> quoted text\n\n---\n\n```go\nfunc Fenced() { println(\"fenced\") }\n```\n\n```text\nno-highlight: remain\n```\n",
			checks: []editorSyntaxExpectation{
				{text: "Heading text", role: "syntaxMarkupHeading", bold: true},
				{text: "span", role: "syntaxTag"},
				{text: "class", role: "syntaxAttribute"}, {text: "\"tag-value\"", role: "syntaxString"},
				{text: "label", role: "syntaxLink", link: true},
				{text: "https://example.test/path", role: "syntaxFunction", italic: true, link: true},
				{text: "<https://standalone.example>", role: "syntaxLink", link: true},
				{text: "bold", bold: true}, {text: "italic", italic: true},
				{text: "inline", role: "syntaxMarkupCode"}, {text: "<code>", role: "syntaxMarkupCode"},
				{text: "strike", strikethrough: true},
				{text: "quoted text", role: "syntaxString"}, {text: "---", role: "syntaxKeyword"},
				{text: "```go", role: "syntaxKeyword"}, {text: "func", role: "syntaxKeyword"},
				{text: "Fenced", role: "syntaxFunction"}, {text: "fenced", role: "syntaxString"},
			},
			plain: []string{"no-highlight: remain"},
		},
		{
			name:     "Go module",
			language: "go.mod",
			source:   "module example.org/demo\ngo 1.27\nrequire (\n\texample.org/lib v1.2.3\n)\nreplace example.org/other => ../other\n",
			checks: []editorSyntaxExpectation{
				{text: "module", role: "syntaxKeyword"}, {text: "example.org/demo", role: "syntaxString"},
				{text: "1.27", role: "syntaxNumber"}, {text: "example.org/lib", role: "syntaxString"},
				{text: "v1.2.3", role: "syntaxNumber"}, {text: "=>", role: "syntaxPunctuation"},
				{text: "../other", role: "syntaxString"},
			},
		},
		{
			name:     "HTML",
			language: "html",
			source:   "<main class=\"demo\">Hello</main>\n",
			checks: []editorSyntaxExpectation{
				{text: "main", role: "syntaxTag"}, {text: "class", role: "syntaxAttribute"},
				{text: "\"demo\"", role: "syntaxString"}, {text: "<", role: "syntaxTag"}, {text: ">", role: "syntaxTag"},
			},
		},
		{
			name:     "Python",
			language: "python",
			source:   "class Demo:\n    def run(self): return 1\n",
			checks: []editorSyntaxExpectation{
				{text: "class", role: "syntaxKeyword"}, {text: "Demo", role: "syntaxType"},
				{text: "run", role: "syntaxFunction"}, {text: "self", role: "syntaxSelf"},
				{text: "return", role: "syntaxKeyword"}, {text: "1", role: "syntaxNumber"},
			},
		},
		{
			name:     "INI",
			language: "ini",
			source:   "[section]\nname = demo\n# note\n",
			checks: []editorSyntaxExpectation{
				{text: "[section]", role: "syntaxKeyword"}, {text: "name", role: "syntaxProperty"},
				{text: "demo", role: "syntaxString"}, {text: "note", role: "syntaxComment"},
			},
		},
		{
			name:     "CSS",
			language: "css",
			source:   ".demo { color: red; }\n",
			checks: []editorSyntaxExpectation{
				{text: "demo", role: "syntaxType"}, {text: "color", role: "syntaxKeyword"},
				{text: "red", role: "syntaxKeyword"},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			lexer := lexers.Get(test.language)
			lines := lexEditorSyntax(context.Background(), lexer, test.source, test.language)
			for _, check := range test.checks {
				span := requireEditorSyntaxSpan(t, test.source, lines, check.text)
				if span.role != check.role || span.bold != check.bold || span.italic != check.italic || span.link != check.link || span.strikethrough != check.strikethrough {
					t.Errorf("style for %q = %+v, want role=%q bold=%t italic=%t link=%t strikethrough=%t",
						check.text, span, check.role, check.bold, check.italic, check.link, check.strikethrough)
				}
			}
			for _, marker := range test.plain {
				if hasEditorSyntaxSpan(t, test.source, lines, marker) {
					t.Errorf("plain content %q unexpectedly has a syntax span", marker)
				}
			}
		})
	}
}

func TestMarkdownLinkStylingDoesNotBleedAcrossParagraph(t *testing.T) {
	const source = "NativeIDEA is the desktop workbench. Match the release layouts. [Reference inventory and acceptance](ROADMAP.md)\n"
	lines := lexEditorSyntax(context.Background(), lexers.Get("markdown"), source, "markdown")
	for _, text := range []string{"NativeIDEA", "Match the release layouts."} {
		span, ok := editorSyntaxSpanAt(source, lines, text)
		if ok && (span.link || span.role == "syntaxLink" || span.role == "syntaxFunction") {
			t.Errorf("plain paragraph text %q inherited link styling: %+v", text, span)
		}
	}
	span := requireEditorSyntaxSpan(t, source, lines, "Reference inventory and acceptance")
	if !span.link || span.role != "syntaxLink" {
		t.Fatalf("Markdown link label style = %+v, want syntaxLink", span)
	}
}

type editorSyntaxExpectation struct {
	text, role                        string
	bold, italic, link, strikethrough bool
}

func requireEditorSyntaxSpan(t *testing.T, source string, lines [][]editorSyntaxSpan, marker string) editorSyntaxSpan {
	t.Helper()
	span, ok := editorSyntaxSpanAt(source, lines, marker)
	if !ok {
		t.Fatalf("no syntax span covers %q", marker)
	}
	return span
}

func hasEditorSyntaxSpan(t *testing.T, source string, lines [][]editorSyntaxSpan, marker string) bool {
	t.Helper()
	_, ok := editorSyntaxSpanAt(source, lines, marker)
	return ok
}

func editorSyntaxSpanAt(source string, lines [][]editorSyntaxSpan, marker string) (editorSyntaxSpan, bool) {
	offset := strings.Index(source, marker)
	if offset < 0 {
		return editorSyntaxSpan{}, false
	}
	line := strings.Count(source[:offset], "\n")
	lineStart := strings.LastIndex(source[:offset], "\n") + 1
	column := workspace.UTF16Len(source[lineStart:offset])
	var found editorSyntaxSpan
	covered := false
	for _, span := range lines[line] {
		if column >= span.start && column < span.end {
			found, covered = span, true
		}
	}
	return found, covered
}

func TestGoSumRemainsPlainText(t *testing.T) {
	const source = "example.org/lib v1.2.3 h1:abc123\n"
	language := (filetypes.Settings{}).Detect("go.sum", source)
	if language != filetypes.PlainText {
		t.Fatalf("go.sum language = %q, want %q", language, filetypes.PlainText)
	}
	lines := lexEditorSyntax(context.Background(), lexers.Get(language), source, language)
	if len(lines) != 2 || len(lines[0]) != 0 {
		t.Fatalf("go.sum syntax spans = %#v, want plain text without spans", lines)
	}
}

func TestGoEditorSyntaxDistinguishesDocCommentsAndDeclarations(t *testing.T) {
	const source = "package main\n\n// Balance returns the total.\nfunc Balance(entries []int) int {\n\t// local comment\n\treturn len(entries)\n}\n"
	files := token.NewFileSet()
	file, err := parser.ParseFile(files, "", source, parser.ParseComments|parser.SkipObjectResolution)
	if err != nil {
		t.Fatal(err)
	}
	docOffset := strings.Index(source, "// Balance returns")
	if !goDocCommentOffsets(files, file)[docOffset] {
		t.Fatalf("Go AST did not identify the declaration comment at byte %d as documentation", docOffset)
	}
	lines := lexEditorSyntax(context.Background(), lexers.Get("go"), source, "go")
	tests := []struct {
		text string
		want string
	}{
		{text: "Balance returns", want: "syntaxDocComment"},
		{text: "Balance(entries", want: "syntaxFunction"},
		{text: "local comment", want: "syntaxComment"},
		{text: "return len", want: "syntaxKeyword"},
		{text: "len", want: "syntaxBuiltin"},
	}
	for _, test := range tests {
		t.Run(test.text, func(t *testing.T) {
			offset := strings.Index(source, test.text)
			if offset < 0 {
				t.Fatalf("test text %q is missing from source", test.text)
			}
			line := strings.Count(source[:offset], "\n")
			lineStart := strings.LastIndex(source[:offset], "\n") + 1
			column := offset - lineStart
			for _, span := range lines[line] {
				if column >= span.start && column < span.end {
					if span.role != test.want {
						t.Fatalf("syntax role for %q = %q, want %q", test.text, span.role, test.want)
					}
					return
				}
			}
			t.Fatalf("no syntax span for %q on line %d", test.text, line)
		})
	}
}

func TestGoEditorColorsFollowTheme(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/editor-colors\n\ngo 1.27\n")
	writeSearchFixture(t, root, "main.go", `package main

const ready = true

// Computes the total.
func Sum(entries []int) int {
	// local marker
	return len(entries)
}

func main() {
	println("literal-only", ready)
}
`)
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:main.go")
	app.WaitFor("id:document-editor >> text:package main", uiWait)

	assertColor := func(selector string, want core.Color) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool { return app.SpanStyle(selector).Color == want })
	}
	assertEditorSurface := func(want core.Color) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			return app.Find("id:editor-island").Style.Background == want && app.Find("id:editor-gutter").Style.Background == want
		})
	}
	assertDocCommentStyle := func(want core.Color) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool {
			style := app.SpanStyle("id:document-editor >> text:Computes the total")
			return style.Color == want && style.Font.Italic
		})
	}

	assertEditorSurface(core.RGB(0xffffff))
	assertColor("id:document-editor >> text:true", core.RGB(0x0033b3))
	assertColor("id:document-editor >> text:literal-only", core.RGB(0x067d17))
	assertColor("id:document-editor >> text:Sum(", core.RGB(0x00627a))
	assertColor("id:document-editor >> text:len", core.RGB(0x000080))
	assertDocCommentStyle(core.RGB(0x8c8c8c))
	if !app.SpanStyle("id:document-editor >> text:local marker").Font.Italic {
		t.Fatal("Islands Light line comments should be italic")
	}

	chooseActionByID(t, app, "appearance.dark")
	assertEditorSurface(core.RGB(0x191a1c))
	assertColor("id:document-editor >> text:true", core.RGB(0xcf8e6d))
	assertColor("id:document-editor >> text:literal-only", core.RGB(0x6aab73))
	assertColor("id:document-editor >> text:Sum(", core.RGB(0x56a8f5))
	assertColor("id:document-editor >> text:len", core.RGB(0x8888c6))
	assertDocCommentStyle(core.RGB(0x5f826b))
	if app.SpanStyle("id:document-editor >> text:local marker").Font.Italic {
		t.Fatal("Islands Dark line comments should use the non-italic comment style")
	}
}

func TestStructuredEditorColorsFollowTheme(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "go.mod", "module example.org/syntax-colors\n\ngo 1.27\n")
	writeSearchFixture(t, root, "go.sum", "example.org/lib v1.2.3 h1:plainhash\n")
	writeSearchFixture(t, root, "service.yaml", "serviceName: native-value\nenabled: true\nreplicas: 3\nversion: 0.1.0\nhot_reload: false\n")
	writeSearchFixture(t, root, "README.md", "# Native heading\n\n<span class=\"html-tag\">markup</span>\n\n[Native link](https://example.test/path) and `inline-code`.\n\n```go\nfunc Fenced() { println(\"fenced-value\") }\n```\n")
	app := startLocalProject(t, root)

	openFile := func(name, visibleText string) {
		t.Helper()
		app.DoublePress("id:folder-entries >> text:" + name)
		app.WaitFor("id:document-editor >> text:"+visibleText, uiWait)
	}
	assertColor := func(selector string, want core.Color) {
		t.Helper()
		app.WaitUntil(uiWait, func() bool { return app.SpanStyle(selector).Color == want })
	}
	assertYAMLScalarColors := func(want core.Color) {
		t.Helper()
		for _, value := range []string{"native-value", "true", " 3", "0.1.0", "false"} {
			assertColor("id:document-editor >> text:"+value, want)
		}
	}

	openFile("service.yaml", "serviceName")
	assertColor("id:document-editor >> text:serviceName", core.RGB(0x0033b3))
	assertYAMLScalarColors(core.RGB(0x080808))

	openFile("go.mod", "example.org/syntax-colors")
	assertColor("id:document-editor >> text:module", core.RGB(0x0033b3))
	assertColor("id:document-editor >> text:example.org/syntax-colors", core.RGB(0x067d17))
	assertColor("id:document-editor >> text:1.27", core.RGB(0x1750eb))

	app.DoublePress("id:folder-entries >> text:README.md")
	app.WaitFor("id:markdown-preview >> text:Native heading", uiWait)
	app.Press("id:markdown.editorOnly")
	app.WaitFor("id:document-editor >> text:Native heading", uiWait)
	assertColor("id:document-editor >> text:Native heading", core.RGB(0x871094))
	assertColor("id:document-editor >> text:span", core.RGB(0x0033b3))
	assertColor("id:document-editor >> text:class", core.RGB(0x174ad4))
	assertColor("id:document-editor >> text:html-tag", core.RGB(0x067d17))
	assertColor("id:document-editor >> text:Native link", core.RGB(0x006dcc))
	assertColor("id:document-editor >> text:inline-code", core.RGB(0x067d17))
	assertColor("id:document-editor >> text:Fenced", core.RGB(0x00627a))
	assertColor("id:document-editor >> text:fenced-value", core.RGB(0x067d17))

	openFile("go.sum", "plainhash")
	if got := app.SpanStyle("id:document-editor >> text:plainhash").Color; got != core.RGB(0x080808) {
		t.Fatalf("go.sum hash color = %#06x, want plain editor text %#06x", got, core.RGB(0x080808))
	}

	openFile("service.yaml", "serviceName")
	chooseActionByID(t, app, "appearance.dark")
	assertColor("id:document-editor >> text:serviceName", core.RGB(schemeColors["syntaxKeyword"][1]))
	assertYAMLScalarColors(core.RGB(schemeColors["editorText"][1]))
	if nsgotest.Target() == "macos" {
		app.Screenshot("yaml-colors-dark")
	}
}

func TestUTF16ToByteOffsetsForLineSpans(t *testing.T) {
	if !isASCIIText("const Source = \"en\"") {
		t.Fatal("expected ASCII string to report isASCIIText=true")
	}
	s := "a中文😀b"
	if isASCIIText(s) {
		t.Fatal("expected UTF-8 string to report isASCIIText=false")
	}
	offs := utf16ToByteOffsets(s)
	// UTF-16 units: 'a'(0), '中'(1), '文'(2), '😀'(3,4), 'b'(5), end(6).
	want := []int{0, 1, 4, 7, 7, 11, 12}
	if len(offs) != len(want) {
		t.Fatalf("utf16ToByteOffsets(%q) len = %d, want %d (%v)", s, len(offs), len(want), offs)
	}
	for i := range want {
		if offs[i] != want[i] {
			t.Fatalf("utf16ToByteOffsets(%q)[%d] = %d, want %d (full=%v)", s, i, offs[i], want[i], offs)
		}
	}
	if got := s[offs[1]:offs[3]]; got != "中文" {
		t.Fatalf("CJK slice = %q, want %q", got, "中文")
	}
	if got := s[offs[3]:offs[5]]; got != "😀" {
		t.Fatalf("emoji slice = %q, want %q", got, "😀")
	}
	if got := s[offs[5]:offs[6]]; got != "b" {
		t.Fatalf("trailing ASCII slice = %q, want %q", got, "b")
	}
}
