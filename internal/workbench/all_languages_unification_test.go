package workbench

import (
	"bufio"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
	"github.com/nativeidea-dev/nativeidea/locales"
)

// runMockGenericLSPServer runs a hermetic stdio LSP process for any language in
// the 60+ catalog, logging initialize options, workspace/didChangeConfiguration,
// CLI arguments, and selected env vars, and responding to hover + formatting.
func runMockGenericLSPServer(serverID string) {
	logFile := os.Getenv("GO_MOCK_GENERIC_LSP_LOG")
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

	record(map[string]any{
		"event":       "startup",
		"serverID":    serverID,
		"args":        os.Args[1:],
		"JAVA_HOME":   os.Getenv("JAVA_HOME"),
		"DOTNET_ROOT": os.Getenv("DOTNET_ROOT"),
		"KOTLIN_HOME": os.Getenv("KOTLIN_HOME"),
	})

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

	for {
		raw, err := readMsg()
		if err != nil {
			return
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
			var p map[string]any
			_ = json.Unmarshal(msg.Params, &p)
			record(map[string]any{
				"event":       "initialize",
				"serverID":    serverID,
				"initOptions": p["initializationOptions"],
			})
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"capabilities": map[string]any{
						"textDocumentSync":           1,
						"hoverProvider":              true,
						"documentFormattingProvider": true,
						"codeActionProvider":         true,
					},
				},
			})
		case "initialized":
		case "workspace/didChangeConfiguration":
			var p map[string]any
			_ = json.Unmarshal(msg.Params, &p)
			record(map[string]any{
				"event":    "didChangeConfiguration",
				"serverID": serverID,
				"settings": p["settings"],
			})
		case "textDocument/didOpen":
			var p struct {
				TextDocument struct {
					URI        string `json:"uri"`
					LanguageID string `json:"languageId"`
					Text       string `json:"text"`
				} `json:"textDocument"`
			}
			if json.Unmarshal(msg.Params, &p) == nil {
				docs[p.TextDocument.URI] = p.TextDocument.Text
				record(map[string]any{
					"event":      "didOpen",
					"serverID":   serverID,
					"languageId": p.TextDocument.LanguageID,
					"uri":        p.TextDocument.URI,
				})
				writeMsg(map[string]any{
					"jsonrpc": "2.0",
					"method":  "textDocument/publishDiagnostics",
					"params": map[string]any{
						"uri": p.TextDocument.URI,
						"diagnostics": []map[string]any{{
							"range": map[string]any{
								"start": map[string]any{"line": 0, "character": 0},
								"end":   map[string]any{"line": 0, "character": 3},
							},
							"severity": 2,
							"source":   serverID,
							"message":  "mock-diag-from-" + serverID,
						}},
					},
				})
			}
		case "textDocument/didChange":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
				ContentChanges []struct {
					Text string `json:"text"`
				} `json:"contentChanges"`
			}
			if json.Unmarshal(msg.Params, &p) == nil && len(p.ContentChanges) > 0 {
				docs[p.TextDocument.URI] = p.ContentChanges[len(p.ContentChanges)-1].Text
			}
		case "textDocument/hover":
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": map[string]any{
					"contents": map[string]any{"kind": "markdown", "value": "Hover from " + serverID},
				},
			})
		case "textDocument/formatting":
			var p struct {
				TextDocument struct {
					URI string `json:"uri"`
				} `json:"textDocument"`
			}
			_ = json.Unmarshal(msg.Params, &p)
			cur := docs[p.TextDocument.URI]
			lines := strings.Split(cur, "\n")
			lastLine := max(0, len(lines)-1)
			lastCol := len(lines[lastLine])
			formatted := strings.TrimSpace(cur) + "\n# formatted-by-" + serverID + "\n"
			writeMsg(map[string]any{
				"jsonrpc": "2.0",
				"id":      msg.ID,
				"result": []map[string]any{{
					"range": map[string]any{
						"start": map[string]any{"line": 0, "character": 0},
						"end":   map[string]any{"line": lastLine, "character": lastCol},
					},
					"newText": formatted,
				}},
			})
		case "shutdown":
			writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
		case "exit":
			return
		default:
			if len(msg.ID) > 0 {
				writeMsg(map[string]any{"jsonrpc": "2.0", "id": msg.ID, "result": nil})
			}
		}
	}
}

func makeMockGenericLSPScript(t *testing.T, dir, fileName, serverID, logFile string) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock LSP wrapper requires a Unix-like host")
	}
	testExe, err := os.Executable()
	if err != nil {
		t.Fatalf("os.Executable: %v", err)
	}
	p := filepath.Join(dir, fileName)
	script := fmt.Sprintf("#!/bin/sh\nexport GO_WANT_MOCK_GENERIC_LSP=%q\nexport GO_MOCK_GENERIC_LSP_LOG=%q\nexec %q \"$@\"\n", serverID, logFile, testExe)
	if err := os.WriteFile(p, []byte(script), 0o755); err != nil {
		t.Fatalf("write mock LSP %s: %v", fileName, err)
	}
	return p
}

func TestLanguageSettingsBridgeToUnifiedLSP(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts require a Unix-like host")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "README.md", "# Bridge Test\n")
	binDir := t.TempDir()

	// Create fake executables for every bridged ecosystem.
	tsServer := writeFakeToolScript(t, binDir, "typescript-language-server", "exit 0")
	denoBin := writeFakeToolScript(t, binDir, "deno", "exit 0")
	biomeBin := writeFakeToolScript(t, binDir, "biome", "exit 0")
	raBin := writeFakeToolScript(t, binDir, "rust-analyzer", "exit 0")
	zlsBin := writeFakeToolScript(t, binDir, "zls", "exit 0")
	rubyLSPBin := writeFakeToolScript(t, binDir, "solargraph", "exit 0")
	clangdBin := writeFakeToolScript(t, binDir, "clangd", "exit 0")
	ktLSPBin := writeFakeToolScript(t, binDir, "kotlin-language-server", "exit 0")
	skLSPBin := writeFakeToolScript(t, binDir, "sourcekit-lsp", "exit 0")
	dartSDK := filepath.Join(t.TempDir(), "dart-sdk")
	if err := os.MkdirAll(filepath.Join(dartSDK, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	dartBin := writeFakeToolScript(t, filepath.Join(dartSDK, "bin"), "dart", "exit 0")

	mgr, _ := newTestToolchainFixture(t, nil)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1040, 720))

	app.Post(func() {
		w.setProjectTrust(root, true, false)
		w.openProject(root)
		// Configure all language settings stores cleanly.
		_ = w.javaPreferences.Set(javaSettings{Global: javaSDKPreferences{JDKHome: "/opt/jdk-21"}})
		_ = w.mavenPreferences.Set(mavenSettings{Global: mavenPreferences{UserSettings: "/opt/m2/settings.xml"}})
		_ = w.gradlePreferences.Set(gradleSettings{Global: gradlePreferences{Home: "/opt/gradle-8", Distribution: "local"}})
		_ = w.typescriptSettings.Set(typescriptSettingsStore{Global: workspace.TypeScriptSettings{
			Enabled: true, ServerPath: tsServer, PackagePath: "/opt/ts", AutoImports: true, InlayHints: true,
		}})
		_ = w.jsFormattersPreferences.Set(jsFormattersSettings{Global: workspace.JSFormattersSettings{
			Biome: workspace.BiomeSettings{Mode: workspace.JSFormatterManual, ExecutablePath: biomeBin, FileGlob: workspace.DefaultBiomeGlob, FormatOnAction: true, RunOnReformat: true},
		}})
		_ = w.rustPreferences.Set(rustSettings{Global: workspace.RustSettings{
			ToolchainLocation: binDir,
			Analyzer: workspace.RustAnalyzerSettings{
				ExecutablePath: raBin, CheckOnSave: true, CheckCommand: workspace.RustCheckCommandClippy,
				AllFeatures: true, Features: "serde, tokio", ProcMacroEnable: true, InlayHintsEnable: true,
			},
		}})
		_ = w.zigPreferences.Set(zigSettings{Global: workspace.ZigSettings{
			ExecutablePath: "/opt/zig/zig",
			ZLS:            workspace.ZLSSettings{ExecutablePath: zlsBin, BuildOnSave: true, SemanticTokens: workspace.ZigSemanticTokensPartial, InlayHints: true},
		}})
		_ = w.dotnetPreferences.Set(dotnetSettings{Global: workspace.DotnetSettings{
			CLIPath: "/opt/dotnet/dotnet", SDKVersion: "9.0.100", BuildConfiguration: workspace.DotnetConfigurationRelease, RestoreOnLoad: true,
		}})
		_ = w.phpSettings.Set(phpSettingsStore{Global: workspace.PHPSettings{
			InterpreterPath: "/opt/php/bin/php", LanguageLevel: "8.4", ComposerPath: "/opt/composer",
		}})
		_ = w.rubySettings.Set(rubySettingsStore{Global: workspace.RubySettings{
			InterpreterPath: "/opt/ruby/bin/ruby", LSPServer: "solargraph", LSPPath: rubyLSPBin, UseBundleExec: true,
		}})
		_ = w.flutterDartSettings.Set(flutterDartSettingsStore{Global: workspace.FlutterDartSettings{
			EnableDartSupport: true, AnalysisServerEnabled: true, DartSDKPath: dartSDK,
		}})
		_ = w.cppPreferences.Set(cppSettingsState{Global: workspace.CppSettings{
			ClangdPath: clangdBin, ClangdArgs: "--background-index", CompileCommandsDir: "build", FallbackFlags: "-std=c++20", InlayHints: true,
		}})
		_ = w.kotlinPreferences.Set(kotlinSettingsState{Global: workspace.KotlinSettings{
			ToolchainPath: "/opt/kotlin", LanguageServerPath: ktLSPBin, JVMTarget: "21", InlayHints: true,
		}})
		_ = w.swiftPreferences.Set(swiftSettingsState{Global: workspace.SwiftSettings{
			ToolchainPath: "/opt/swift", SourceKitLSPPath: skLSPBin, BuildSystem: "swiftpm", InlayHints: true,
		}})
	})
	app.WaitFor("id:folder-entries >> text:README.md", uiWait)

	app.Post(func() {
		tree := w.project.Get()
		// 1. TypeScript honors ServerPath -> typescript-language-server
		tsPlan := w.selectLSPForFile(tree, "typescript", "index.ts")
		if tsPlan.Primary == nil || tsPlan.Primary.Spec.ID != "typescript-language-server" || tsPlan.Primary.Resolution.Path != tsServer {
			t.Errorf("TS plan = %+v, want typescript-language-server at %s", tsPlan.Primary, tsServer)
		}
		// JS Runtime = Deno switches primary to deno with custom RuntimePath
		_ = w.jsRuntimePreferences.Set(jsRuntimeSettings{Global: workspace.JSRuntimeSettings{
			RuntimeKind: workspace.JSRuntimeDeno, RuntimePath: denoBin,
		}})
		denoPlan := w.selectLSPForFile(tree, "javascript", "mod.js")
		if denoPlan.Primary == nil || denoPlan.Primary.Spec.ID != "deno" || denoPlan.Primary.Resolution.Path != denoBin {
			t.Errorf("Deno runtime plan = %+v, want deno at %s", denoPlan.Primary, denoBin)
		}

		// 2. Rust, Zig, Ruby, Dart, C++, Kotlin, Swift selection bridges
		checkPath := func(lang, file, wantID, wantPath string) {
			p := w.selectLSPForFile(tree, lang, file)
			if p.Primary == nil || p.Primary.Spec.ID != wantID || p.Primary.Resolution.Path != wantPath {
				t.Errorf("%s plan = %+v, want %s at %s", lang, p.Primary, wantID, wantPath)
			}
		}
		checkPath("rust", "main.rs", "rust-analyzer", raBin)
		checkPath("zig", "main.zig", "zls", zlsBin)
		checkPath("ruby", "app.rb", "solargraph", rubyLSPBin)
		checkPath("dart", "main.dart", "dart-language-server", dartBin)
		checkPath("cpp", "main.cpp", "clangd", clangdBin)
		checkPath("kotlin", "Main.kt", "kotlin-language-server", ktLSPBin)
		checkPath("swift", "Main.swift", "sourcekit-lsp", skLSPBin)

		// 3. Dedicated Go & Dart file types never launch duplicate sessions via usesUnifiedLSP.
		for _, dedicated := range []string{"go", "go.mod", "go.work", "dart"} {
			if !isDedicatedLSPFileType(dedicated) {
				t.Errorf("isDedicatedLSPFileType(%q) = false, want true", dedicated)
			}
		}

		// 4. Verify per-server customization payloads (Java jdtls, Rust, Zig, .NET, PHP, C++, Kotlin, Swift).
		jdtCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "jdtls"})
		if !slices.Contains(jdtCustom.Env, "JAVA_HOME=/opt/jdk-21") {
			t.Errorf("jdtls env missing JAVA_HOME: %v", jdtCustom.Env)
		}
		if got := lookupConfigSection(jdtCustom.Config, "java.configuration.maven.userSettings"); got != "/opt/m2/settings.xml" {
			t.Errorf("jdtls maven userSettings = %v", got)
		}
		if got := lookupConfigSection(jdtCustom.Config, "java.import.gradle.home"); got != "/opt/gradle-8" {
			t.Errorf("jdtls gradle home = %v", got)
		}

		raCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "rust-analyzer"})
		if got := lookupConfigSection(raCustom.Config, "rust-analyzer.check.command"); got != "clippy" {
			t.Errorf("rust-analyzer check.command = %v", got)
		}
		zlsCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "zls"})
		if got := lookupConfigSection(zlsCustom.Config, "zls.zig_exe_path"); got != "/opt/zig/zig" {
			t.Errorf("zls zig_exe_path = %v", got)
		}
		dnCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "roslyn"})
		if !slices.Contains(dnCustom.Env, "DOTNET_ROOT=/opt/dotnet") {
			t.Errorf("roslyn env missing DOTNET_ROOT: %v", dnCustom.Env)
		}
		phpCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "intelephense"})
		if got := lookupConfigSection(phpCustom.Config, "intelephense.environment.phpVersion"); got != "8.4" {
			t.Errorf("intelephense phpVersion = %v", got)
		}
		cppCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "clangd"})
		if !slices.Contains(cppCustom.Args, "--background-index") || !slices.Contains(cppCustom.Args, "--compile-commands-dir="+filepath.Join(root, "build")) {
			t.Errorf("clangd args = %v", cppCustom.Args)
		}
		ktCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "kotlin-language-server"})
		if !slices.Contains(ktCustom.Env, "KOTLIN_HOME=/opt/kotlin") || lookupConfigSection(ktCustom.Config, "kotlin.compiler.jvm.target") != "21" {
			t.Errorf("kotlin customization = %+v", ktCustom)
		}
		swCustom := w.lspSessionCustomizationFor(tree, lsp.ServerSpec{ID: "sourcekit-lsp"})
		if !slices.Contains(swCustom.Args, "--default-workspace-type") || !slices.Contains(swCustom.Args, "swiftpm") {
			t.Errorf("sourcekit-lsp args = %v", swCustom.Args)
		}
	})
	app.Settle()
}

func TestDeclarativeLanguagesMockLSPDiagnosticsStatusChipAndFormatting(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell mock LSP wrapper requires a Unix-like host")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "config.yaml", "name: demo\n")
	writeSearchFixture(t, root, "Cargo.toml", "[package]\nname = \"demo\"\n")
	writeSearchFixture(t, root, "query.sql", "SELECT 1;\n")
	writeSearchFixture(t, root, "script.sh", "#!/bin/sh\necho hi\n")
	writeSearchFixture(t, root, "init.lua", "local x = 1\n")
	writeSearchFixture(t, root, "README.md", "# Demo\n")
	writeSearchFixture(t, root, "Main.java", "public class Main {\nvoid run() {\n}\n}\n")

	binDir := t.TempDir()
	logFile := filepath.Join(t.TempDir(), "mock-lsp.jsonl")
	yamlBin := makeMockGenericLSPScript(t, binDir, "yaml-language-server", "yaml-language-server", logFile)
	taploBin := makeMockGenericLSPScript(t, binDir, "taplo", "taplo", logFile)
	jdtlsBin := makeMockGenericLSPScript(t, binDir, "jdtls", "jdtls", logFile)

	mgr, _ := newTestToolchainFixture(t, map[string]string{
		"yaml-language-server": yamlBin,
		"taplo":                taploBin,
		"jdtls":                jdtlsBin,
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 720))

	app.Post(func() {
		_ = w.javaPreferences.Set(javaSettings{Global: javaSDKPreferences{JDKHome: "/opt/jdk-21"}})
		_ = w.saveActionPreferences.Set(saveActionPreferences{Reformat: true})
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:config.yaml", uiWait)

	// 1. Open YAML -> activates yaml-language-server via unified internal/lsp, publishes diagnostics, shows status chip, and formats on Save!
	app.DoublePress("id:folder-entries >> text:config.yaml")
	app.WaitFor("id:editor-text >> text:name: demo", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-lsp.status") && strings.Contains(app.Find("id:editor-lsp.status").Props.Label, "YAML Language Server")
	})
	app.WaitUntil(goLanguageWait, func() bool {
		var diags int
		app.Post(func() {
			if tree := w.project.Get(); tree != nil && tree.lsp != nil {
				diags = len(tree.lsp.diagnostics.Get()["config.yaml"])
			}
		})
		app.Settle()
		return diags > 0
	})

	// Trigger Save -> generic LSP formatting fallback formats config.yaml!
	app.Post(func() {
		if b := w.active.Get(); b != nil {
			b.dirty.Set(true)
			w.saveActive()
		}
	})
	app.WaitUntil(goLanguageWait, func() bool {
		data, err := os.ReadFile(filepath.Join(root, "config.yaml"))
		return err == nil && strings.Contains(string(data), "formatted-by-yaml-language-server")
	})

	// 2. Open Java -> activates jdtls with JAVA_HOME=/opt/jdk-21 and displays Java toolchain in status bar popup!
	app.DoublePress("id:folder-entries >> text:Main.java")
	app.WaitFor("id:editor-text >> text:public class Main", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-lsp.status") && strings.Contains(app.Find("id:editor-lsp.status").Props.Label, "Eclipse JDT.LS")
	})
	app.Press("id:editor-lsp.status")
	app.WaitFor("id:editor-lsp.popup", uiWait)
	app.WaitFor("id:editor-lsp.entry.jdtls", uiWait)
	if got := app.Find("id:editor-lsp.langs.jdtls").Text; got != "java" {
		t.Fatalf("jdtls language tag = %q, want java", got)
	}
	app.Key("escape")

	app.WaitUntil(goLanguageWait, func() bool {
		data, err := os.ReadFile(logFile)
		return err == nil && strings.Contains(string(data), `"serverID":"jdtls"`) && strings.Contains(string(data), `"/opt/jdk-21"`)
	})

	// 3. Open missing declarative language (init.lua -> lua-language-server) -> shows missing-LSP balloon!
	app.DoublePress("id:folder-entries >> text:init.lua")
	app.WaitFor("id:editor-text >> text:local x = 1", uiWait)
	app.WaitFor("id:lsp.missing.install", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return app.Exists("id:editor-lsp.status") && strings.Contains(app.Find("id:editor-lsp.status").Props.Label, "Lua Language Server")
	})
}

func TestCppKotlinSwiftSettingsPagesAndCMakeLink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts require a Unix-like host")
	}
	// Verify EN + zh-Hans Settings Search for Swift (C/C++ and Kotlin hidden pages are removed from search).
	for _, tc := range []struct {
		queryEN, queryZH, pageID, zhLabel string
	}{
		{"sourcekit-lsp", "Swift", swiftSettingsPage, "Swift"},
	} {
		enItems := settingsSections(locales.In("en"), tc.queryEN, true, fileIconThemeSettings{}, actionCatalog{})
		if !settingsContainsPage(enItems, tc.pageID) {
			t.Fatalf("EN search %q did not match %s", tc.queryEN, tc.pageID)
		}
		zhItems := settingsSections(locales.In("zh-Hans"), tc.queryZH, true, fileIconThemeSettings{}, actionCatalog{})
		if item := findSettingsTreeItem(zhItems, tc.pageID); item == nil || item.Label != tc.zhLabel {
			t.Fatalf("ZH search %q for %s = %#v, want label %q", tc.queryZH, tc.pageID, item, tc.zhLabel)
		}
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "README.md", "# Bridge Test\n")
	binDir := t.TempDir()
	clangdBin := writeFakeToolScript(t, binDir, "clangd", `echo "clangd version 19.1.7"`)
	clangFmtBin := writeFakeToolScript(t, binDir, "clang-format", `echo "clang-format version 19.1.7"`)
	_ = writeFakeToolScript(t, binDir, "kotlinc", `echo "info: kotlinc-jvm 2.1.0"`)
	ktLSPBin := writeFakeToolScript(t, binDir, "kotlin-language-server", `echo "kotlin-language-server 1.3.13"`)
	ktfmtBin := writeFakeToolScript(t, binDir, "ktfmt", `echo "ktfmt 0.54"`)
	skBin := writeFakeToolScript(t, binDir, "sourcekit-lsp", `echo "sourcekit-lsp 6.0.3"`)
	swFmtBin := writeFakeToolScript(t, binDir, "swift-format", `echo "swift-format 6.0.3"`)
	// Shadow any system JVM kotlinc (e.g. /usr/bin/kotlinc on Ubuntu runners)
	// so Detect Toolchain does not exceed its 5s probe timeout on slow JVM startup.
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries", uiWait)

	openDirect := func(pageID string) *nsgotest.Surface {
		app.Post(func() { w.showSettingsPage(pageID) })
		return app.Surface("id:settings.window")
	}

	// 1. C / C++ Settings: detect, Reset, Apply, Reopen, and Open CMake Settings link.
	settings := openDirect(cppSettingsPage)
	settings.WaitFor("id:languages.cpp", uiWait)
	settings.Type("id:settings.cpp.clangdPath", clangdBin)
	settings.Type("id:settings.cpp.clangFormatPath", clangFmtBin)
	settings.Press("id:settings.cpp.detect")
	waitTextContains(t, settings, "id:settings.cpp.status", "clangd version 19.1.7")
	settings.Press("id:settings.reset")
	if got := settings.Find("id:settings.cpp.clangdPath").Text; got != "" {
		t.Fatalf("C++ Reset did not restore clangdPath: %q", got)
	}
	settings.Type("id:settings.cpp.clangdPath", clangdBin)
	settings.Type("id:settings.cpp.clangdArgs", "--background-index")
	settings.Type("id:settings.cpp.clangFormatPath", clangFmtBin)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left C++ settings pending")
	}
	// Link directly to CMake settings page.
	settings.Press("id:settings.cpp.openCMake")
	settings.WaitFor("id:build.cmake", uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	// Reopen and verify C++ persisted.
	settings = openDirect(cppSettingsPage)
	settings.WaitFor("id:languages.cpp", uiWait)
	if got := settings.Find("id:settings.cpp.clangdPath").Text; got != clangdBin {
		t.Fatalf("reopened clangdPath = %q, want %q", got, clangdBin)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 2. Kotlin Settings: detect, Apply, Cancel/Reopen persistence.
	settings = openDirect(kotlinSettingsPage)
	settings.WaitFor("id:languages.kotlin", uiWait)
	settings.Type("id:settings.kotlin.serverPath", ktLSPBin)
	settings.Type("id:settings.kotlin.formatterPath", ktfmtBin)
	settings.Press("id:settings.kotlin.detect")
	waitTextContains(t, settings, "id:settings.kotlin.status", "kotlin-language-server 1.3.13")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openDirect(kotlinSettingsPage)
	settings.WaitFor("id:languages.kotlin", uiWait)
	if got := settings.Find("id:settings.kotlin.serverPath").Text; got != ktLSPBin {
		t.Fatalf("reopened Kotlin serverPath = %q, want %q", got, ktLSPBin)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 3. Swift Settings: aligned Xcode toolchain path, Apply, Reopen persistence.
	_ = skBin
	_ = swFmtBin
	xcodeDir := t.TempDir()
	settings = openSettingsSearchResult(t, app, "Xcode", "Swift")
	settings.WaitFor("id:languages.swift", uiWait)
	settings.WaitFor("id:settings.swift.toolchainPath", uiWait)
	settings.Type("id:settings.swift.toolchainPath", xcodeDir)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	settings = openSettingsSearchResult(t, app, "Xcode", "Swift")
	settings.WaitFor("id:languages.swift", uiWait)
	if got := settings.Find("id:settings.swift.toolchainPath").Text; got != xcodeDir {
		t.Fatalf("reopened Swift toolchainPath = %q, want %q", got, xcodeDir)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestUnifiedFormatProviderAndActionsOnSaveAcrossLanguages(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts require a Unix-like host")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "biome.json", `{}`)
	writeSearchFixture(t, root, "app.ts", "const x=1\n")
	writeSearchFixture(t, root, "Main.java", "public class Main {\nvoid run() {\n}\n}\n")
	writeSearchFixture(t, root, "main.rs", "fn main(){}\n")
	writeSearchFixture(t, root, "main.zig", "pub fn main() void {}\n")
	writeSearchFixture(t, root, "main.cpp", "int main(){return 0;}\n")
	writeSearchFixture(t, root, "untrusted.rs", "fn untrusted(){}\n")

	binDir := t.TempDir()
	biomeStub := writeFakeToolScript(t, binDir, "biome", `printf "// formatted-by-biome\n"; cat`)
	rustfmtStub := writeFakeToolScript(t, binDir, "rustfmt", `printf "// formatted-by-rustfmt\n"; cat`)
	zigStub := writeFakeToolScript(t, binDir, "zig", `printf "// formatted-by-zig\n"; cat`)
	clangFmtStub := writeFakeToolScript(t, binDir, "clang-format", `printf "// formatted-by-clang-format\n"; cat`)

	mgr, _ := newTestToolchainFixture(t, map[string]string{
		"rustfmt":      rustfmtStub,
		"zig":          zigStub,
		"clang-format": clangFmtStub,
	})

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 720))

	app.Post(func() {
		jsFmt := workspace.DefaultJSFormattersSettings()
		jsFmt.Biome.Mode = workspace.JSFormatterManual
		jsFmt.Biome.ExecutablePath = biomeStub
		jsFmt.Biome.RunOnReformat = true
		jsFmt.Biome.RunOnSave = true
		_ = w.jsFormattersPreferences.Set(jsFormattersSettings{Global: jsFmt})
		_ = w.zigPreferences.Set(zigSettings{Global: workspace.ZigSettings{ExecutablePath: zigStub}})
		_ = w.cppPreferences.Set(cppSettingsState{Global: workspace.CppSettings{ClangFormatPath: clangFmtStub, ClangFormatStyle: "LLVM"}})
		_ = w.saveActionPreferences.Set(saveActionPreferences{Reformat: true})
		w.openProject(root)
	})
	app.WaitFor("id:folder-entries >> text:app.ts", uiWait)

	saveAndExpect := func(file, substr string) {
		t.Helper()
		app.DoublePress("id:folder-entries >> text:" + file)
		app.WaitUntil(uiWait, func() bool {
			var cur string
			app.Post(func() {
				if b := w.active.Get(); b != nil {
					cur = b.path.Get()
				}
			})
			app.Settle()
			return cur == file
		})
		app.Post(func() {
			if b := w.active.Get(); b != nil {
				b.dirty.Set(true)
				w.saveActive()
			}
		})
		app.WaitUntil(goLanguageWait, func() bool {
			data, err := os.ReadFile(filepath.Join(root, file))
			return err == nil && strings.Contains(string(data), substr)
		})
	}

	saveAndExpect("app.ts", "formatted-by-biome")
	saveAndExpect("Main.java", "    void run() {")
	saveAndExpect("main.rs", "formatted-by-rustfmt")
	saveAndExpect("main.zig", "formatted-by-zig")
	saveAndExpect("main.cpp", "formatted-by-clang-format")

	// Verify Restricted Mode blocks external formatters on Save!
	app.Post(func() {
		w.setProjectTrust(root, false, false)
		w.project.Get().trusted.Set(false)
		w.project.Get().root.SetRestricted(true)
	})
	app.Settle()
	app.DoublePress("id:folder-entries >> text:untrusted.rs")
	app.WaitFor("id:editor-text >> text:untrusted", uiWait)
	app.Post(func() {
		if b := w.active.Get(); b != nil {
			b.dirty.Set(true)
			w.saveActive()
		}
	})
	app.WaitUntil(uiWait, func() bool {
		return readOnUI(app, func() bool {
			tree := w.project.Get()
			b := w.active.Get()
			return tree != nil && b != nil && !b.dirty.Get() && tree.writing["untrusted.rs"] == nil
		})
	})
	data, err := os.ReadFile(filepath.Join(root, "untrusted.rs"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(data), "formatted-by-rustfmt") {
		t.Fatalf("external formatter ran in Restricted Mode: %q", string(data))
	}
}
