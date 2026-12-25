package workbench

import (
	"bufio"
	"context"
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
	"github.com/nsgo-dev/nsgo/ui"

	"github.com/nativeidea-dev/nativeidea-plugin-sdk/pkg/pluginapi"
	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

// TestMockJavaNavigationLSPHelperProcess runs a deterministic stdio JSON-RPC LSP
// server for Java files when invoked with GO_WANT_MOCK_JAVA_NAV_LSP=1.
func TestMockJavaNavigationLSPHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MOCK_JAVA_NAV_LSP") != "1" {
		return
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

	var rootURI string
	docs := make(map[string]string)

	makeLoc := func(relPath string, line, startCol, endCol int) map[string]any {
		u := strings.TrimSuffix(rootURI, "/") + "/" + strings.TrimPrefix(relPath, "/")
		return map[string]any{
			"uri": u,
			"range": map[string]any{
				"start": map[string]any{"line": line, "character": startCol},
				"end":   map[string]any{"line": line, "character": endCol},
			},
		}
	}

	readFileText := func(uri string) string {
		if text, ok := docs[uri]; ok {
			return text
		}
		if p, ok := lsp.LocalPathFromURI(uri); ok {
			if data, err := os.ReadFile(p); err == nil {
				return string(data)
			}
		}
		return ""
	}

	wordAtPos := func(text string, pos lsp.Position) (string, int, int) {
		lines := strings.Split(text, "\n")
		if pos.Line < 0 || pos.Line >= len(lines) {
			return "", 0, 0
		}
		line := strings.TrimSuffix(lines[pos.Line], "\r")
		col := pos.Character
		if col < 0 {
			col = 0
		}
		if col > len(line) {
			col = len(line)
		}
		isWord := func(b byte) bool {
			return (b >= 'a' && b <= 'z') || (b >= 'A' && b <= 'Z') || (b >= '0' && b <= '9') || b == '_'
		}
		l, r := col, col
		for l > 0 && isWord(line[l-1]) {
			l--
		}
		for r < len(line) && isWord(line[r]) {
			r++
		}
		return line[l:r], l, r
	}

	const (
		mapperRel  = "src/main/java/com/example/shop/dao/OrderMapper.java"
		serviceRel = "src/main/java/com/example/shop/service/OrderServiceImpl.java"
		xmlRel     = "src/main/resources/mapper/OrderMapper.xml"
	)

	findInFile := func(relPath, needle string) (int, int) {
		u := strings.TrimSuffix(rootURI, "/") + "/" + relPath
		text := readFileText(u)
		return findSubstringUTF16(text, needle)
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
		}
		if json.Unmarshal(raw, &msg) != nil {
			continue
		}
		switch msg.Method {
		case "initialize":
			var p struct {
				RootURI string `json:"rootUri"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			rootURI = p.RootURI
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"capabilities": map[string]any{
						"textDocumentSync":   1,
						"definitionProvider": true,
						"referencesProvider": true,
					},
				},
			})

		case "shutdown":
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})

		case "exit":
			os.Exit(0)

		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI  string `json:"uri"`
					Text string `json:"text"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			docs[p.TextDocument.URI] = p.TextDocument.Text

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
			}

		case "textDocument/definition":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				Position lsp.Position `json:"position"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			text := readFileText(p.TextDocument.URI)
			word, startCol, endCol := wordAtPos(text, p.Position)
			var result []map[string]any
			if strings.HasSuffix(p.TextDocument.URI, mapperRel) {
				switch word {
				case "emptyDefMethod":
					// Simulate an LSP returning empty when definition is queried on a declaration.
					result = nil
				case "insertOrder", "archiveOrder", "dupTarget", "dupOnlyOne":
					result = []map[string]any{makeLoc(mapperRel, p.Position.Line, startCol, endCol)}
				}
			} else if strings.HasSuffix(p.TextDocument.URI, serviceRel) {
				if word == "insertOrder" {
					line, col := findInFile(mapperRel, "insertOrder")
					result = []map[string]any{makeLoc(mapperRel, line, col, col+len("insertOrder"))}
				}
			}
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})

		case "textDocument/references":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				Position lsp.Position `json:"position"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			text := readFileText(p.TextDocument.URI)
			word, startCol, endCol := wordAtPos(text, p.Position)
			var result []map[string]any
			switch word {
			case "insertOrder":
				// Intentionally include self as well to verify self-declaration filtering!
				svcLine, svcCol := findInFile(serviceRel, "insertOrder")
				result = []map[string]any{
					makeLoc(mapperRel, p.Position.Line, startCol, endCol),
					makeLoc(serviceRel, svcLine, svcCol, svcCol+len("insertOrder")),
				}
			case "archiveOrder":
				// 0 callers (only self, which must be filtered out).
				result = []map[string]any{
					makeLoc(mapperRel, p.Position.Line, startCol, endCol),
				}
			case "dupTarget":
				// Returns BOTH the same XML location as the plugin AND a Java caller.
				xmlLine, xmlCol := findInFile(xmlRel, `id="dupTarget"`)
				svcLine, svcCol := findInFile(serviceRel, "dupTarget")
				result = []map[string]any{
					makeLoc(xmlRel, xmlLine, xmlCol+4, xmlCol+4+len("dupTarget")),
					makeLoc(serviceRel, svcLine, svcCol, svcCol+len("dupTarget")),
				}
			case "dupOnlyOne":
				// Returns ONLY the exact same XML target as the plugin (0 Java callers).
				xmlLine, xmlCol := findInFile(xmlRel, `id="dupOnlyOne"`)
				result = []map[string]any{
					makeLoc(xmlRel, xmlLine, xmlCol+4, xmlCol+4+len("dupOnlyOne")),
				}
			case "emptyDefMethod":
				svcLine, svcCol := findInFile(serviceRel, "emptyDefMethod")
				result = []map[string]any{
					makeLoc(serviceRel, svcLine, svcCol, svcCol+len("emptyDefMethod")),
				}
			}
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": result})
		}
	}
}

func makeMockJavaNavLSPWrapper(t *testing.T, dir string) string {
	t.Helper()
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	scriptPath := filepath.Join(dir, "jdtls")
	script := fmt.Sprintf("#!/bin/sh\nGO_WANT_MOCK_JAVA_NAV_LSP=1 exec %q -test.run=^TestMockJavaNavigationLSPHelperProcess$ \"$@\"\n", exe)
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatal(err)
	}
	return scriptPath
}

func TestUsagesPopupNavigationHelpers(t *testing.T) {
	// 1. locationMatchesCursor: inclusive bounds + zero-width start + path normalization.
	wordRng := editor.Range{
		Start: editor.Position{Line: 5, Column: 9},
		End:   editor.Position{Line: 5, Column: 20},
	}
	selfLoc := workspace.SourceLocation{
		Path:  "./src/main/java/OrderMapper.java",
		Start: workspace.Position{Line: 5, Column: 9},
		End:   workspace.Position{Line: 5, Column: 20},
	}
	if !locationMatchesCursor(selfLoc, "src/main/java/OrderMapper.java", editor.Position{Line: 5, Column: 20}, wordRng) {
		t.Fatal("expected inclusive end column to match cursor")
	}
	zeroWidthSelf := workspace.SourceLocation{
		Path:  "src/main/java/OrderMapper.java",
		Start: workspace.Position{Line: 5, Column: 9},
		End:   workspace.Position{Line: 5, Column: 9},
	}
	if !locationMatchesCursor(zeroWidthSelf, "src/main/java/OrderMapper.java", editor.Position{Line: 5, Column: 14}, wordRng) {
		t.Fatal("expected zero-width start inside wordRange to match cursor")
	}
	otherFile := workspace.SourceLocation{
		Path:  "src/main/resources/mapper/OrderMapper.xml",
		Start: workspace.Position{Line: 5, Column: 9},
		End:   workspace.Position{Line: 5, Column: 20},
	}
	if locationMatchesCursor(otherFile, "src/main/java/OrderMapper.java", editor.Position{Line: 5, Column: 12}, wordRng) {
		t.Fatal("different file must never match cursor")
	}

	// 2. dedupeNavigationLocations: merges plugin zero-width + LSP full range, preserves primary order.
	pluginXML := workspace.SourceLocation{
		Path:  "src/main/resources/mapper/OrderMapper.xml",
		Start: workspace.Position{Line: 4, Column: 16},
		End:   workspace.Position{Line: 4, Column: 16},
	}
	lspXML := workspace.SourceLocation{
		Path:  "./src/main/resources/mapper/OrderMapper.xml",
		Start: workspace.Position{Line: 4, Column: 16},
		End:   workspace.Position{Line: 4, Column: 27},
	}
	lspCaller := workspace.SourceLocation{
		Path:  "src/main/java/OrderServiceImpl.java",
		Start: workspace.Position{Line: 11, Column: 20},
		End:   workspace.Position{Line: 11, Column: 31},
	}
	merged := dedupeNavigationLocations([]workspace.SourceLocation{pluginXML}, []workspace.SourceLocation{lspXML, lspCaller})
	if len(merged) != 2 {
		t.Fatalf("dedupeNavigationLocations len = %d, want 2: %+v", len(merged), merged)
	}
	if merged[0].Path != pluginXML.Path || merged[0].End.Column != 27 {
		t.Fatalf("expected plugin XML first with upgraded End column 27, got %+v", merged[0])
	}
	if merged[1] != lspCaller {
		t.Fatalf("expected caller second, got %+v", merged[1])
	}

	// 3. isDeclarationSite: true for method declarations, false for member calls and XML.
	javaMapper := "package com.example.shop.dao;\n\npublic interface OrderMapper {\n    void insertOrder(OrderRecord order);\n}\n"
	declPos := editor.Position{Line: 3, Column: 12}
	declRng := symbolRangeAt(javaMapper, workspace.Position(declPos))
	if !isDeclarationSite(javaMapper, "java", nil, 1, "OrderMapper.java", declPos, declRng) {
		t.Fatal("expected Java interface method declaration to be detected as declaration site")
	}

	javaCall := "package com.example.shop.service;\n\npublic class OrderServiceImpl {\n    void save(OrderRecord order) {\n        orderMapper.insertOrder(order);\n    }\n}\n"
	callPos := editor.Position{Line: 4, Column: 23}
	callRng := symbolRangeAt(javaCall, workspace.Position(callPos))
	if isDeclarationSite(javaCall, "java", nil, 1, "OrderServiceImpl.java", callPos, callRng) {
		t.Fatal("expected member call site orderMapper.insertOrder(order) NOT to be detected as declaration site")
	}

	xmlDoc := "<mapper namespace=\"com.example.shop.dao.OrderMapper\">\n    <insert id=\"insertOrder\">INSERT INTO orders VALUES (1)</insert>\n</mapper>\n"
	xmlPos := editor.Position{Line: 1, Column: 18}
	xmlRng := symbolRangeAt(xmlDoc, workspace.Position(xmlPos))
	if isDeclarationSite(xmlDoc, "xml", nil, 1, "OrderMapper.xml", xmlPos, xmlRng) {
		t.Fatal("expected XML statement id NOT to be detected as code declaration site")
	}

	// 4. inferHighlightSpan + usagesPopupHeaderInfo.
	s, e := inferHighlightSpan(`<insert id="insertOrder" parameterType="OrderRecord">`, 12, "insertOrder")
	if got := `<insert id="insertOrder" parameterType="OrderRecord">`[s:e]; got != "insertOrder" {
		t.Fatalf("inferHighlightSpan = %q, want insertOrder", got)
	}
	sig, container := usagesPopupHeaderInfo(javaMapper, "src/main/java/com/example/shop/dao/OrderMapper.java", nil, 1, declPos, "insertOrder")
	if sig != "insertOrder(OrderRecord order)" {
		t.Fatalf("header signature = %q, want insertOrder(OrderRecord order)", sig)
	}
	if container != "com.example.shop.dao.OrderMapper" {
		t.Fatalf("header container = %q, want com.example.shop.dao.OrderMapper", container)
	}
}

func TestCtrlClickMergedPluginAndLSPUsagesPopup(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX wrapper script for mock LSP process")
	}

	runPlatformFlow := func(t *testing.T, env core.Environment, clickMods core.Modifiers, fullSuite bool) {
		t.Helper()
		root := t.TempDir()
		binDir := t.TempDir()
		jdtlsBin := makeMockJavaNavLSPWrapper(t, binDir)

		const (
			mapperRel  = "src/main/java/com/example/shop/dao/OrderMapper.java"
			serviceRel = "src/main/java/com/example/shop/service/OrderServiceImpl.java"
			xmlRel     = "src/main/resources/mapper/OrderMapper.xml"
		)

		mapperSrc := strings.Join([]string{
			"package com.example.shop.dao;",
			"",
			"import com.example.shop.model.OrderRecord;",
			"",
			"public interface OrderMapper {",
			"    void insertOrder(OrderRecord order);",
			"    void archiveOrder(Long id);",
			"    void dupTarget(Long id);",
			"    void dupOnlyOne(Long id);",
			"    void emptyDefMethod(Long id);",
			"}",
		}, "\n") + "\n"

		serviceSrc := strings.Join([]string{
			"package com.example.shop.service;",
			"",
			"import com.example.shop.dao.OrderMapper;",
			"import com.example.shop.model.OrderRecord;",
			"",
			"public class OrderServiceImpl {",
			"    private OrderMapper orderMapper;",
			"",
			"    public void createOrder(OrderRecord order) {",
			"        orderMapper.insertOrder(order);",
			"    }",
			"",
			"    public void cleanup(Long id) {",
			"        orderMapper.dupTarget(id);",
			"    }",
			"",
			"    public void runEmptyDef(Long id) {",
			"        orderMapper.emptyDefMethod(id);",
			"    }",
			"}",
		}, "\n") + "\n"

		xmlSrc := strings.Join([]string{
			`<?xml version="1.0" encoding="UTF-8"?>`,
			`<mapper namespace="com.example.shop.dao.OrderMapper">`,
			``,
			`    <!-- insert order -->`,
			`    <insert id="insertOrder" parameterType="com.example.shop.model.OrderRecord">`,
			`        INSERT INTO orders(id) VALUES (#{id})`,
			`    </insert>`,
			``,
			`    <update id="archiveOrder">`,
			`        UPDATE orders SET status = 'ARCHIVED' WHERE id = #{id}`,
			`    </update>`,
			``,
			`    <delete id="dupTarget">`,
			`        DELETE FROM orders WHERE id = #{id}`,
			`    </delete>`,
			``,
			`    <delete id="dupOnlyOne">`,
			`        DELETE FROM orders WHERE id = #{id}`,
			`    </delete>`,
			``,
			`    <select id="emptyDefMethod" resultType="int">`,
			`        SELECT 1 FROM orders WHERE id = #{id}`,
			`    </select>`,
			`</mapper>`,
		}, "\n") + "\n"

		writeSearchFixture(t, root, "pom.xml", "<project><modelVersion>4.0.0</modelVersion></project>\n")
		writeSearchFixture(t, root, mapperRel, mapperSrc)
		writeSearchFixture(t, root, serviceRel, serviceSrc)
		writeSearchFixture(t, root, xmlRel, xmlSrc)

		mgr, _ := newTestToolchainFixture(t, map[string]string{
			"jdtls": jdtlsBin,
		})

		var w *workbench
		app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
			cx.ProvideStorage(t.Name(), 0)
			cx.Storage().Clear()
			cx.SetLocale("en")
			w = newWorkbench(cx)
			w.toolchain = mgr
			return w.view()
		}, nsgotest.Environment(env), nsgotest.Size(1160, 780))

		app.Post(func() { w.openProject(root) })
		app.WaitFor("id:project-trust.dialog", uiWait)
		app.Press("id:project-trust.accept")
		app.WaitForGone("id:project-trust.dialog", uiWait)

		// Register an in-process plugin definition provider mirroring MybatisX's
		// RegisterDefinitionProvider(languages: ["java", "kotlin", "xml"]).
		xmlLineFor := func(id string) (int, int) {
			line, col := findSubstringUTF16(xmlSrc, fmt.Sprintf(`id="%s"`, id))
			return line, col + 4
		}
		app.Post(func() {
			w.plugins.ext.definitionProviders["mock.mybatisx:def"] = pluginDefinitionProvider{
				pluginID:  "mock.mybatisx",
				id:        "def",
				languages: []string{"java", "xml"},
				priority:  10,
				testInvoke: func(raw []byte) ([]byte, error) {
					var req pluginapi.DefinitionProviderRequest
					if err := json.Unmarshal(raw, &req); err != nil {
						return nil, err
					}
					if !strings.HasSuffix(req.Path, "OrderMapper.java") {
						return json.Marshal(pluginapi.DefinitionProviderResponse{Handled: false})
					}
					sym := symbolAt(req.Text, workspace.Position{Line: req.Line, Column: req.Column})
					switch sym {
					case "insertOrder", "archiveOrder", "dupTarget", "dupOnlyOne", "emptyDefMethod":
						line, col := xmlLineFor(sym)
						return json.Marshal(pluginapi.DefinitionProviderResponse{
							Handled: true,
							Locations: []pluginapi.EditorLocation{{
								Path:   xmlRel,
								Line:   line,
								Column: col,
								Label:  fmt.Sprintf("<statement id=%q> (OrderMapper.xml)", sym),
								Detail: xmlRel,
							}},
						})
					}
					return json.Marshal(pluginapi.DefinitionProviderResponse{Handled: false})
				},
			}
		})
		app.Settle()

		openRelFile := func(rel string, waitText string) {
			app.Post(func() {
				w.openEditor(w.project.Get().root, rel, editorOpening{})
			})
			app.WaitFor("id:editor-text >> text:"+waitText, uiWait)
		}

		openRelFile(mapperRel, "insertOrder")

		// (a) Ctrl/Cmd+Click on insertOrder declaration: LSP definition=self + plugin XML + LSP Java caller -> inline popup!
		pt := editorPointForSubstring(t, app, w, "insertOrder")
		app.PressAtWith("id:editor-text", pt, clickMods)
		app.WaitFor("id:usages.popup", 6*time.Second)
		if got := app.Find("id:usages.popup.title").Text; got != "insertOrder(OrderRecord order)" {
			t.Fatalf("popup title = %q, want insertOrder(OrderRecord order)", got)
		}
		if got := app.Find("id:usages.popup.container").Text; got != "com.example.shop.dao.OrderMapper" {
			t.Fatalf("popup container = %q, want com.example.shop.dao.OrderMapper", got)
		}
		if got := app.Find("id:usages.popup.count").Text; got != "2 usages" {
			t.Fatalf("popup count = %q, want 2 usages", got)
		}
		app.WaitFor("id:usages.popup.item.0 >> text:OrderMapper.xml", uiWait)
		app.WaitFor("id:usages.popup.item.1 >> text:OrderServiceImpl.java", uiWait)
		if got := app.Find("id:usages.popup.footer").Text; got != xmlRel {
			t.Fatalf("popup footer = %q, want %q", got, xmlRel)
		}

		// Verify bold highlight spans on matched symbol in both popup rows.
		var hasBoldXML, hasBoldJava bool
		app.Post(func() {
			p := w.project.Get().usagesPopup.Get()
			if p != nil && len(p.items) == 2 {
				s0 := usagesPopupLineSpans(w.cx, p.items[0])
				for _, sp := range s0 {
					if sp.Content == "insertOrder" && sp.Style.FontWeight == ui.Bold {
						hasBoldXML = true
					}
				}
				s1 := usagesPopupLineSpans(w.cx, p.items[1])
				for _, sp := range s1 {
					if sp.Content == "insertOrder" && sp.Style.FontWeight == ui.Bold {
						hasBoldJava = true
					}
				}
			}
		})
		app.Settle()
		if !hasBoldXML || !hasBoldJava {
			t.Fatalf("expected bold match span on insertOrder in both rows, got xml=%v java=%v", hasBoldXML, hasBoldJava)
		}

		// Keyboard Down moves highlight to OrderServiceImpl.java and updates footer; Enter jumps to OrderServiceImpl.java:10 (0-based 9)!
		app.Key("Down")
		app.WaitUntil(uiWait, func() bool {
			return app.Exists("id:usages.popup.footer") && app.Find("id:usages.popup.footer").Text == serviceRel
		})
		app.Key("Enter")
		app.WaitForGone("id:usages.popup", uiWait)
		waitPostCondition(t, app, 4*time.Second, "Enter navigates to OrderServiceImpl.java line 10", func() bool {
			tab := w.active.Get()
			return tab != nil && sameNavigationPath(tab.path.Get(), serviceRel) && tab.caret.Get().Line == 9
		})

		if !fullSuite {
			return
		}

		// (c) Ctrl/Cmd+Click on call site orderMapper.insertOrder(order) in OrderServiceImpl.java -> direct jump to OrderMapper.java:6, NO popup!
		callPt := editorPointForSubstring(t, app, w, "insertOrder")
		app.PressAtWith("id:editor-text", callPt, clickMods)
		waitPostCondition(t, app, 4*time.Second, "call site Ctrl/Cmd+Click jumps straight to OrderMapper.java line 6", func() bool {
			tab := w.active.Get()
			return tab != nil && sameNavigationPath(tab.path.Get(), mapperRel) && tab.caret.Get().Line == 5
		})
		if app.Exists("id:usages.popup") {
			t.Fatal("call site Ctrl/Cmd+Click must not open usages popup")
		}

		// Keyboard Go to Declaration or Usages (Cmd/Ctrl+B / goDeclarationID) uses the exact same unified logic!
		app.Post(func() {
			tab := w.active.Get()
			line, col := findSubstringUTF16(tab.text, "insertOrder")
			w.jumpTo(tab, editor.Position{Line: line, Column: col + 2}, false)
			w.runAction(goDeclarationID)
		})
		app.WaitFor("id:usages.popup", 6*time.Second)
		app.WaitFor("id:usages.popup.item.0 >> text:OrderMapper.xml", uiWait)
		app.WaitFor("id:usages.popup.item.1 >> text:OrderServiceImpl.java", uiWait)

		// Clicking row 0 jumps directly to OrderMapper.xml line 5 (0-based 4)!
		app.Press("id:usages.popup.item.0")
		app.WaitForGone("id:usages.popup", uiWait)
		waitPostCondition(t, app, 4*time.Second, "clicking XML row jumps to OrderMapper.xml line 5", func() bool {
			tab := w.active.Get()
			return tab != nil && sameNavigationPath(tab.path.Get(), xmlRel) && tab.caret.Get().Line == 4
		})

		// Re-open OrderMapper.java, verify Escape dismisses the popup without navigating.
		openRelFile(mapperRel, "insertOrder")
		pt = editorPointForSubstring(t, app, w, "insertOrder")
		app.PressAtWith("id:editor-text", pt, clickMods)
		app.WaitFor("id:usages.popup", 6*time.Second)
		app.Key("Escape")
		app.WaitForGone("id:usages.popup", uiWait)
		var stayedOnMapper bool
		app.Post(func() {
			tab := w.active.Get()
			stayedOnMapper = tab != nil && sameNavigationPath(tab.path.Get(), mapperRel)
		})
		app.Settle()
		if !stayedOnMapper {
			t.Fatal("Escape dismissal must keep active tab on OrderMapper.java")
		}

		// Verify "Open in Find Tool Window" button exports BOTH XML + Java caller to Find Usages dock.
		app.PressAtWith("id:editor-text", pt, clickMods)
		app.WaitFor("id:usages.popup", 6*time.Second)
		app.Press("id:usages.popup.open-tool-window")
		app.WaitForGone("id:usages.popup", uiWait)
		app.WaitFor("id:usages-tool-window", uiWait)
		waitPostCondition(t, app, 5*time.Second, "Find Usages dock contains both XML and Java caller", func() bool {
			active := w.project.Get().usages.active.Get()
			if active == nil || active.running.Get() {
				return false
			}
			rows := active.rows.Get()
			var sawXML, sawSvc bool
			for _, h := range rows {
				if sameNavigationPath(h.Path, xmlRel) {
					sawXML = true
				}
				if sameNavigationPath(h.Path, serviceRel) {
					sawSvc = true
				}
			}
			return sawXML && sawSvc
		})

		// (b) 1 XML mapping + 0 Java callers (archiveOrder) -> fast path jumps directly to OrderMapper.xml line 9 (0-based 8)!
		openRelFile(mapperRel, "archiveOrder")
		archPt := editorPointForSubstring(t, app, w, "archiveOrder")
		app.PressAtWith("id:editor-text", archPt, clickMods)
		waitPostCondition(t, app, 5*time.Second, "single XML target jumps directly to OrderMapper.xml line 9", func() bool {
			tab := w.active.Get()
			return tab != nil && sameNavigationPath(tab.path.Get(), xmlRel) && tab.caret.Get().Line == 8
		})
		if app.Exists("id:usages.popup") {
			t.Fatal("single target must jump directly without opening popup")
		}

		// (d1) Deduplication: plugin + LSP return the SAME XML target plus 1 Java caller -> exactly 2 items!
		openRelFile(mapperRel, "dupTarget")
		dupPt := editorPointForSubstring(t, app, w, "dupTarget")
		app.PressAtWith("id:editor-text", dupPt, clickMods)
		app.WaitFor("id:usages.popup", 6*time.Second)
		if got := app.Find("id:usages.popup.count").Text; got != "2 usages" {
			t.Fatalf("deduplicated popup count = %q, want 2 usages", got)
		}
		if app.Exists("id:usages.popup.item.2") {
			t.Fatal("expected deduplicated popup with exactly 2 items, found item.2")
		}
		app.Key("Escape")
		app.WaitForGone("id:usages.popup", uiWait)

		// (d2) Deduplication to 1 target: plugin + LSP return ONLY the same XML target -> direct jump!
		dupOnePt := editorPointForSubstring(t, app, w, "dupOnlyOne")
		app.PressAtWith("id:editor-text", dupOnePt, clickMods)
		waitPostCondition(t, app, 5*time.Second, "deduplicated single target jumps directly to OrderMapper.xml line 17", func() bool {
			tab := w.active.Get()
			return tab != nil && sameNavigationPath(tab.path.Get(), xmlRel) && tab.caret.Get().Line == 16
		})
		if app.Exists("id:usages.popup") {
			t.Fatal("deduplicated single target must jump directly without popup")
		}

		// (e) Empty LSP definition on declaration + plugin XML + LSP caller -> still opens merged popup!
		openRelFile(mapperRel, "emptyDefMethod")
		emptyPt := editorPointForSubstring(t, app, w, "emptyDefMethod")
		app.PressAtWith("id:editor-text", emptyPt, clickMods)
		app.WaitFor("id:usages.popup", 6*time.Second)
		if got := app.Find("id:usages.popup.count").Text; got != "2 usages" {
			t.Fatalf("empty-def popup count = %q, want 2 usages", got)
		}
		app.WaitFor("id:usages.popup.item.0 >> text:OrderMapper.xml", uiWait)
		app.WaitFor("id:usages.popup.item.1 >> text:OrderServiceImpl.java", uiWait)
		app.Key("Escape")
		app.WaitForGone("id:usages.popup", uiWait)
	}

	t.Run("macOS_CmdClick_FullFlow", func(t *testing.T) {
		env := core.Environment{Locale: "en-US", OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: true}
		runPlatformFlow(t, env, core.Modifiers{Platform: true}, true)
	})

	t.Run("Windows_CtrlClick_PopupAndJump", func(t *testing.T) {
		env := core.Environment{Locale: "en-US", OS: core.OSWindows, Idiom: core.IdiomDesktop, Dark: true}
		runPlatformFlow(t, env, core.Modifiers{Control: true}, false)
	})
}

func TestUsagesPopupBuildItemsSnippetAndOffsets(t *testing.T) {
	root := t.TempDir()
	xmlRel := "src/main/resources/mapper/OrderMapper.xml"
	javaRel := "src/main/java/com/example/shop/service/OrderServiceImpl.java"
	writeSearchFixture(t, root, xmlRel, "<mapper>\n    <insert id=\"insertOrder\" parameterType=\"Order\">\n</mapper>\n")
	writeSearchFixture(t, root, javaRel, "class S {\n    void run() {\n        orderMapper.insertOrder(o);\n    }\n}\n")

	folder, err := workspace.OpenFolder(root)
	if err != nil {
		t.Fatal(err)
	}
	locs := []workspace.SourceLocation{
		{Path: xmlRel, Start: workspace.Position{Line: 1, Column: 16}, End: workspace.Position{Line: 1, Column: 16}},
		{Path: javaRel, Start: workspace.Position{Line: 2, Column: 20}, End: workspace.Position{Line: 2, Column: 31}},
	}
	items := buildUsagesPopupItems(context.Background(), folder, nil, nil, locs, 1, "insertOrder")
	if len(items) != 2 {
		t.Fatalf("len(items) = %d, want 2", len(items))
	}
	if !items[0].fromPlugin || items[0].fileName != "OrderMapper.xml" || items[0].lineNumber != 2 {
		t.Fatalf("unexpected item[0]: %+v", items[0])
	}
	if got := items[0].lineText[items[0].matchStart:items[0].matchEnd]; got != "insertOrder" {
		t.Fatalf("item[0] match = %q, want insertOrder (line=%q)", got, items[0].lineText)
	}
	if items[1].fromPlugin || items[1].fileName != "OrderServiceImpl.java" || items[1].lineNumber != 3 {
		t.Fatalf("unexpected item[1]: %+v", items[1])
	}
	if got := items[1].lineText[items[1].matchStart:items[1].matchEnd]; got != "insertOrder" {
		t.Fatalf("item[1] match = %q, want insertOrder (line=%q)", got, items[1].lineText)
	}
}
