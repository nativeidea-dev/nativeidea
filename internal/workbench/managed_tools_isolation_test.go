package workbench

import (
	"archive/zip"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/internal/lsp"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/internal/workspace"
)

type staticMultiToolReleaseProvider struct {
	assets map[string]toolchain.ReleaseAsset
}

func (p *staticMultiToolReleaseProvider) LatestRelease(_ context.Context, spec toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
	a, ok := p.assets[spec.ID]
	if !ok {
		return toolchain.ReleaseInfo{}, toolchain.ErrNoReleaseProvider
	}
	if a.BinaryName == "" {
		a.BinaryName = spec.BinaryName
	}
	return toolchain.ReleaseInfo{
		Version: a.Version,
		Asset:   &a,
	}, nil
}

func TestPreferencesSanitizeStaleThirdPartyIDEPaths(t *testing.T) {
	staleLSP := "/home/dev/Library/Application Support/com.example.siblingide/tools/java-analyzer/java-analyzer"
	staleDbg := "/home/dev/Library/Application Support/com.example.siblingide/tools/java-debug/java-debug-adapter"
	legitCustom := "/opt/custom/bin/jdtls"

	normGlobal := normalizeLSPGlobalPreferences(languageServersGlobalPreferences{
		Overrides: map[string]lsp.ServerConfig{
			"java-analyzer": {Mode: toolchain.ModeCustom, CustomPath: staleLSP},
			"jdtls":         {Mode: toolchain.ModeCustom, CustomPath: legitCustom},
		},
		CustomServers: []lsp.ServerSpec{
			{ID: "custom-stale", Name: "Stale", Command: staleLSP, Languages: []string{"java"}},
		},
	})
	if _, exists := normGlobal.Overrides["java-analyzer"]; exists {
		t.Fatalf("stale third-party LSP override was not stripped: %+v", normGlobal.Overrides["java-analyzer"])
	}
	if got := normGlobal.Overrides["jdtls"].CustomPath; got != legitCustom {
		t.Fatalf("legitimate custom LSP path = %q, want %q", got, legitCustom)
	}
	if len(normGlobal.CustomServers) != 1 || normGlobal.CustomServers[0].Command != "" {
		t.Fatalf("stale third-party custom server command was not cleared: %+v", normGlobal.CustomServers)
	}

	normProj := normalizeLSPProjectPreferences(languageServersProjectPreferences{
		Overrides: map[string]lsp.ServerConfig{
			"java-analyzer": {Mode: toolchain.ModeCustom, CustomPath: staleLSP},
		},
	})
	if len(normProj.Overrides) != 0 {
		t.Fatalf("stale project LSP override was not stripped: %+v", normProj.Overrides)
	}

	normDbg := normalizeDebuggerGeneralPreferences(debuggerGeneralPreferences{
		GDBExecutable:     staleDbg,
		LLDBDAPExecutable: "/home/dev/.vscode/extensions/llvm.lldb/bin/lldb-dap",
		CustomPaths: map[string]string{
			"java-debug": staleDbg,
			"dlv":        "/opt/custom/bin/dlv",
		},
	})
	if normDbg.GDBExecutable != "" || normDbg.LLDBDAPExecutable != "" {
		t.Fatalf("stale third-party debugger paths were not stripped: gdb=%q lldb=%q", normDbg.GDBExecutable, normDbg.LLDBDAPExecutable)
	}
	if _, exists := normDbg.CustomPaths["java-debug"]; exists {
		t.Fatalf("stale java-debug custom path was not stripped: %+v", normDbg.CustomPaths)
	}
	if got := normDbg.CustomPaths["dlv"]; got != "/opt/custom/bin/dlv" {
		t.Fatalf("legitimate dlv custom path = %q, want /opt/custom/bin/dlv", got)
	}

	// Non-packaged go-run mode ("default" app data dir): passing actual managedToolsDir preserves its own tools.
	defaultToolsDir := filepath.Join(t.TempDir(), "Library", "Application Support", "default", "tools")
	ownTool := filepath.Join(defaultToolsDir, "gopls", "0.18.0", "gopls")
	normOwn := normalizeLSPGlobalPreferencesForToolsDir(languageServersGlobalPreferences{
		Overrides: map[string]lsp.ServerConfig{
			"gopls": {Mode: toolchain.ModeCustom, CustomPath: ownTool},
		},
	}, defaultToolsDir)
	if got := normOwn.Overrides["gopls"].CustomPath; got != ownTool {
		t.Fatalf("own managed tool under default tools dir was unexpectedly stripped: got %q, want %q", got, ownTool)
	}
}

func TestPersistedLSPAndDebuggerPreferencesUnmarshalScrubsThirdPartyPaths(t *testing.T) {
	staleLSP := "/home/dev/Library/Application Support/com.example.siblingide/tools/java-analyzer/java-analyzer"
	staleDbg := "/home/dev/Library/Application Support/com.example.siblingide/tools/java-debug/java-debug-adapter"
	legitCustom := "/opt/custom/bin/jdtls"

	var globalLSP languageServersGlobalPreferences
	rawGlobal, err := json.Marshal(map[string]any{
		"overrides": map[string]any{
			"java-analyzer": map[string]any{"mode": "custom", "customPath": staleLSP},
			"jdtls":         map[string]any{"mode": "custom", "customPath": legitCustom},
		},
		"customServers": []map[string]any{
			{"id": "custom-stale", "name": "Stale", "command": staleLSP, "languages": []string{"java"}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawGlobal, &globalLSP); err != nil {
		t.Fatalf("unmarshal global LSP prefs: %v", err)
	}
	if cfg, exists := globalLSP.Overrides["java-analyzer"]; exists {
		t.Fatalf("unmarshal retained stale java-analyzer ModeCustom override: %+v", cfg)
	}
	if got := globalLSP.Overrides["jdtls"].CustomPath; got != legitCustom {
		t.Fatalf("unmarshal dropped legitimate custom path: got %q, want %q", got, legitCustom)
	}
	if len(globalLSP.CustomServers) != 1 || globalLSP.CustomServers[0].Command != "" {
		t.Fatalf("unmarshal retained stale custom server command: %+v", globalLSP.CustomServers)
	}

	var projLSP languageServersProjectPreferences
	rawProj, err := json.Marshal(map[string]any{
		"overrides": map[string]any{
			"java-analyzer": map[string]any{"mode": "custom", "customPath": staleLSP, "disabled": false},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawProj, &projLSP); err != nil {
		t.Fatalf("unmarshal project LSP prefs: %v", err)
	}
	if cfg := projLSP.Overrides["java-analyzer"]; cfg.CustomPath != "" || cfg.Mode == toolchain.ModeCustom {
		t.Fatalf("project unmarshal retained stale ModeCustom/CustomPath: %+v", cfg)
	}

	var dbgPrefs debuggerGeneralPreferences
	rawDbg, err := json.Marshal(map[string]any{
		"gdbExecutable":     staleDbg,
		"lldbDapExecutable": "/home/dev/.vscode/extensions/llvm.lldb/bin/lldb-dap",
		"customPaths":       map[string]string{"java-debug": staleDbg, "dlv": "/opt/custom/bin/dlv"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawDbg, &dbgPrefs); err != nil {
		t.Fatalf("unmarshal debugger prefs: %v", err)
	}
	if dbgPrefs.GDBExecutable != "" || dbgPrefs.LLDBDAPExecutable != "" || dbgPrefs.CustomPaths["java-debug"] != "" {
		t.Fatalf("debugger unmarshal retained stale third-party paths: %+v", dbgPrefs)
	}
	if dbgPrefs.CustomPaths["dlv"] != "/opt/custom/bin/dlv" {
		t.Fatalf("debugger unmarshal dropped legitimate custom path: %+v", dbgPrefs.CustomPaths)
	}

	// Bridged language settings must also ignore third-party IDE paths without setting ModeCustom.
	_, bridged := resolveBridgedLSPSelection(t.TempDir(), "", lspBridgeInputs{
		cppPrefs: workspace.CppSettings{ClangdPath: staleLSP},
		ktPrefs:  workspace.KotlinSettings{LanguageServerPath: staleLSP},
		ruffPrefs: pythonRuffPreferences{
			Enabled:        true,
			Source:         pythonToolSourceCustom,
			ExecutablePath: staleLSP,
		},
	}, nil, nil)
	for _, id := range []string{"clangd", "kotlin-language-server", "ruff"} {
		if cfg, ok := bridged[id]; ok && (cfg.CustomPath != "" || cfg.Mode == toolchain.ModeCustom) {
			t.Fatalf("resolveBridgedLSPSelection leaked third-party path for %s: %+v", id, cfg)
		}
	}
}

func TestResolveGoplsExecutablePrefersNativeIDEAManagedOverSystemPATH(t *testing.T) {
	baseRoot := t.TempDir()
	nativeDataDir := filepath.Join(baseRoot, "Library", "Application Support", "local.nativeidea.workbench")
	projectRoot := t.TempDir()

	binExt := ""
	if runtime.GOOS == "windows" {
		binExt = ".exe"
	}
	systemDir := filepath.Join(baseRoot, "usr-local-bin")
	systemGopls := filepath.Join(systemDir, "gopls"+binExt)
	if err := os.MkdirAll(systemDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(systemGopls, []byte("#!/bin/sh\necho system-gopls\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", systemDir)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("#!/bin/sh\necho managed-gopls 0.18.0\n"))
	}))
	defer srv.Close()

	mgr := toolchain.NewManager(nativeDataDir, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL))
	goplsSpec, ok := toolchain.LookupSpec("gopls")
	if !ok {
		t.Fatal("gopls spec missing")
	}
	if _, err := mgr.Install(context.Background(), goplsSpec, toolchain.ReleaseAsset{
		Version: "0.18.0",
		URL:     srv.URL + "/gopls",
		Format:  toolchain.ArchiveRaw,
	}, nil); err != nil {
		t.Fatalf("install managed gopls: %v", err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(800, 600))
	waitProjectOpen(t, app, w)

	resolved := readOnUI(app, func() string {
		return w.resolveGoplsExecutable(w.project.Get())
	})
	wantPrefix := filepath.Join(nativeDataDir, "tools", "gopls") + string(os.PathSeparator)
	if !strings.HasPrefix(resolved, wantPrefix) {
		t.Fatalf("resolveGoplsExecutable = %q, want managed gopls under %q (over system PATH %q)", resolved, wantPrefix, systemGopls)
	}
}

func TestResolveDAPAdapterBinaryRespectsPreferredDebuggerAndIsolation(t *testing.T) {
	baseRoot := t.TempDir()
	appSupport := filepath.Join(baseRoot, "Library", "Application Support")
	nativeDataDir := filepath.Join(appSupport, "local.nativeidea.workbench")
	siblingTools := filepath.Join(appSupport, "com.example.siblingide", "tools")
	legitBinDir := filepath.Join(baseRoot, "usr-local-bin")
	projectRoot := t.TempDir()

	binExt := ""
	if runtime.GOOS == "windows" {
		binExt = ".exe"
	}
	writeExe := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho ok\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	siblingGDB := filepath.Join(siblingTools, "gdb", "gdb"+binExt)
	siblingLLDB := filepath.Join(siblingTools, "swift", "bin", "lldb-dap"+binExt)
	siblingRdbg := filepath.Join(siblingTools, "ruby", "rdbg"+binExt)
	siblingFlutter := filepath.Join(siblingTools, "flutter", "bin", "flutter"+binExt)
	legitGDB := filepath.Join(legitBinDir, "gdb"+binExt)
	legitCodeLLDB := filepath.Join(legitBinDir, "codelldb"+binExt)
	writeExe(siblingGDB)
	writeExe(siblingLLDB)
	writeExe(siblingRdbg)
	writeExe(siblingFlutter)
	writeExe(legitGDB)
	writeExe(legitCodeLLDB)

	// Pollute PATH: sibling gdb FIRST, then legit bin dir (containing both gdb and codelldb).
	t.Setenv("PATH", strings.Join([]string{
		filepath.Dir(siblingGDB),
		filepath.Dir(siblingLLDB),
		filepath.Dir(siblingRdbg),
		filepath.Dir(siblingFlutter),
		legitBinDir,
	}, string(os.PathListSeparator)))

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("#!/bin/sh\necho managed-lldb-dap\n"))
	}))
	defer srv.Close()

	mgr := toolchain.NewManager(nativeDataDir, toolchain.WithHTTPClient(srv.Client()), toolchain.WithAllowedDownloadHosts(srv.URL))

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(800, 600))

	// 1. PreferredDebugger == "gdb": must skip sibling IDE gdb and resolve legit GDB,
	//    NOT prematurely fall over to codelldb.
	cppSpec, _ := w.debugAdapterRegistry().ByID("cpp-codelldb")
	gotGDB := readOnUI(app, func() string {
		_ = w.cppPreferences.Set(cppSettingsState{
			Global: workspace.CppSettings{PreferredDebugger: "gdb"},
		})
		bin, _, _ := w.resolveDAPAdapterBinary(projectRoot, cppSpec, goRunConfig{TypeID: "cmake-app"})
		return bin
	})
	if gotGDB != legitGDB {
		t.Fatalf("PreferredDebugger=gdb resolved %q, want legit GDB %q", gotGDB, legitGDB)
	}

	// 2. PreferredDebugger == "lldb-dap": must prefer NativeIDEA managed lldb-dap.
	lldbSpec, _ := toolchain.LookupSpec("lldb-dap")
	if _, err := mgr.Install(context.Background(), lldbSpec, toolchain.ReleaseAsset{
		Version: "19.1.0",
		URL:     srv.URL + "/lldb-dap",
		Format:  toolchain.ArchiveRaw,
	}, nil); err != nil {
		t.Fatalf("install managed lldb-dap: %v", err)
	}
	gotLLDB := readOnUI(app, func() string {
		_ = w.cppPreferences.Set(cppSettingsState{
			Global: workspace.CppSettings{PreferredDebugger: "lldb-dap"},
		})
		bin, _, _ := w.resolveDAPAdapterBinary(projectRoot, cppSpec, goRunConfig{TypeID: "cmake-app"})
		return bin
	})
	wantLLDBPrefix := filepath.Join(nativeDataDir, "tools", "lldb-dap") + string(os.PathSeparator)
	if !strings.HasPrefix(gotLLDB, wantLLDBPrefix) {
		t.Fatalf("PreferredDebugger=lldb-dap resolved %q, want managed binary under %q", gotLLDB, wantLLDBPrefix)
	}

	// 3. swift-lldb, rdbg, and dart-debug must reject third-party IDE SDK/toolchain paths.
	swiftSpec, _ := w.debugAdapterRegistry().ByID("swift-lldb")
	rdbgSpec, _ := w.debugAdapterRegistry().ByID("rdbg")
	dartSpec, _ := w.debugAdapterRegistry().ByID("dart-debug")
	gotThree := readOnUI(app, func() [3]string {
		_ = w.swiftPreferences.Set(swiftSettingsState{
			Global: workspace.SwiftSettings{ToolchainPath: filepath.Dir(filepath.Dir(siblingLLDB))},
		})
		_ = w.rubySettings.Set(rubySettingsStore{
			Global: workspace.RubySettings{InterpreterPath: filepath.Join(filepath.Dir(siblingRdbg), "ruby")},
		})
		_ = w.flutterDartSettings.Set(flutterDartSettingsStore{
			Global: workspace.FlutterDartSettings{FlutterSDKPath: filepath.Dir(filepath.Dir(siblingFlutter))},
		})
		sw, _, _ := w.resolveDAPAdapterBinary(projectRoot, swiftSpec, goRunConfig{TypeID: "swift-run"})
		rb, _, _ := w.resolveDAPAdapterBinary(projectRoot, rdbgSpec, goRunConfig{TypeID: "ruby-script"})
		fl, _, _ := w.resolveDAPAdapterBinary(projectRoot, dartSpec, goRunConfig{TypeID: "flutter"})
		return [3]string{sw, rb, fl}
	})
	gotSwift, gotRdbg, gotFlutter := gotThree[0], gotThree[1], gotThree[2]
	if strings.Contains(gotSwift, "com.example.siblingide") {
		t.Fatalf("swift-lldb leaked sibling IDE binary: %q", gotSwift)
	}
	if gotRdbg != "" {
		t.Fatalf("rdbg leaked sibling IDE binary: %q", gotRdbg)
	}
	if gotFlutter != "" {
		t.Fatalf("dart-debug(flutter) leaked sibling IDE binary: %q", gotFlutter)
	}
}

func TestLanguageServersAndDebuggersStrictlyUseNativeIDEAManagedDir(t *testing.T) {
	baseRoot := t.TempDir()
	appSupport := filepath.Join(baseRoot, "Library", "Application Support")
	nativeDataDir := filepath.Join(appSupport, "local.nativeidea.workbench")
	siblingIDEDir := filepath.Join(appSupport, "com.example.siblingide")
	projectRoot := t.TempDir()

	// Populate a sibling third-party IDE directory with valid java-debug, jdtls, and java-analyzer artifacts.
	binExt := ""
	if runtime.GOOS == "windows" {
		binExt = ".exe"
	}
	writeExe := func(p string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("#!/bin/sh\necho sibling\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	siblingJavaDebugBin := filepath.Join(siblingIDEDir, "tools", "java-debug", "java-debug-adapter"+binExt)
	siblingJavaAnalyzerBin := filepath.Join(siblingIDEDir, "tools", "java-analyzer", "java-analyzer"+binExt)
	siblingJDTLSBin := filepath.Join(siblingIDEDir, "lsp", "jdtls", "bin", "jdtls"+binExt)
	writeExe(siblingJavaDebugBin)
	writeExe(siblingJavaAnalyzerBin)
	writeExe(siblingJDTLSBin)
	siblingJar := filepath.Join(siblingIDEDir, "tools", "java-debug", "extension", "server", "com.microsoft.java.debug.plugin-0.53.2.jar")
	if err := os.MkdirAll(filepath.Dir(siblingJar), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(siblingJar, []byte("PK\x03\x04sibling"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Pollute PATH with the sibling IDE directories.
	t.Setenv("PATH", strings.Join([]string{
		filepath.Dir(siblingJavaDebugBin),
		filepath.Dir(siblingJavaAnalyzerBin),
		filepath.Dir(siblingJDTLSBin),
	}, string(os.PathListSeparator)))

	// Serve deterministic local archives for NativeIDEA managed installs.
	var vsixBuf bytes.Buffer
	zw := zip.NewWriter(&vsixBuf)
	jw, err := zw.Create("extension/server/com.microsoft.java.debug.plugin-0.53.2.jar")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = jw.Write([]byte("PK\x03\x04nativeidea-managed"))
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/java-debug.vsix":
			_, _ = w.Write(vsixBuf.Bytes())
		case "/java-analyzer":
			_, _ = w.Write([]byte("#!/bin/sh\necho java-analyzer 0.3.36\n"))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	provider := &staticMultiToolReleaseProvider{
		assets: map[string]toolchain.ReleaseAsset{
			"java-debug": {
				Version: "0.60.1",
				URL:     srv.URL + "/java-debug.vsix",
				Format:  toolchain.ArchiveVSIX,
			},
			"java-analyzer": {
				Version: "0.3.36",
				URL:     srv.URL + "/java-analyzer",
				Format:  toolchain.ArchiveRaw,
			},
		},
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.toolchain = toolchain.NewManager(
			nativeDataDir,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithAllowedDownloadHosts(srv.URL),
			toolchain.WithReleaseProvider(provider),
		)
		openTrustedFixture(t, w, projectRoot)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 740))
	waitProjectOpen(t, app, w)

	expectedToolsDir := filepath.Join(nativeDataDir, "tools")

	// 1. Before any NativeIDEA install, JDT.LS must NOT receive sibling IDE's java-debug JAR,
	//    and DAP adapter resolution must NOT resolve sibling IDE's java-debug binary.
	customBefore := readOnUI(app, func() lspSessionCustomization {
		return w.lspSessionCustomizationFor(w.project.Get(), lsp.ServerSpec{ID: "jdtls"})
	})
	if bundles, ok := customBefore.InitOptions["bundles"]; ok {
		t.Fatalf("jdtls InitOptions[bundles] leaked sibling JAR before install: %#v", bundles)
	}
	dapSpec, ok := w.debugAdapterRegistry().ByID("java-debug")
	if !ok {
		t.Fatal("java-debug DAP spec missing")
	}
	binBefore := readOnUI(app, func() string {
		bin, _, _ := w.resolveDAPAdapterBinary(projectRoot, dapSpec, goRunConfig{TypeID: "application"})
		return bin
	})
	if binBefore != "" {
		t.Fatalf("resolveDAPAdapterBinary leaked sibling IDE binary: %q", binBefore)
	}

	// 2. Open Settings > Language Servers and verify java-analyzer shows Not Installed
	//    and displays NativeIDEA's own managed directory path (and updates reactively on locale switch).
	app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)

	settings.Type("id:settings.languageServers.filter", "java-analyzer")
	settings.WaitFor("id:settings.languageServers.row.java-analyzer", uiWait)
	settings.Press("id:settings.languageServers.row.java-analyzer")
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	settings.WaitFor("id:settings.languageServers.managedDir", uiWait)
	if got := settings.Find("id:settings.languageServers.managedDir").Text; !strings.Contains(got, expectedToolsDir) {
		t.Fatalf("LSP managedDir hint = %q, want it to contain NativeIDEA tools dir %q", got, expectedToolsDir)
	}
	if got := settings.Find("id:settings.languageServers.sourceValue").Text; got != "Not installed" {
		t.Fatalf("java-analyzer initial source = %q, want Not installed", got)
	}

	// Verify live locale reactivity on managedDirHintNode.
	app.Post(func() { w.cx.SetLocale("zh-Hans") })
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.managedDir") &&
			strings.HasPrefix(settings.Find("id:settings.languageServers.managedDir").Text, "托管安装目录：")
	})
	app.Post(func() { w.cx.SetLocale("en") })
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.managedDir") &&
			strings.HasPrefix(settings.Find("id:settings.languageServers.managedDir").Text, "Managed directory:")
	})

	// Install java-analyzer via UI and verify it installs strictly inside NativeIDEA's managed directory.
	settings.Press("id:settings.languageServers.install")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.badge.java-analyzer") &&
			settings.Find("id:settings.languageServers.badge.java-analyzer").Text == "Installed"
	})
	if got := settings.Find("id:settings.languageServers.sourceValue").Text; got != "IDE-managed" {
		t.Fatalf("java-analyzer installed source = %q, want IDE-managed", got)
	}
	if got := settings.Find("id:settings.languageServers.binaryPathValue").Text; !strings.HasPrefix(got, filepath.Join(expectedToolsDir, "java-analyzer")+string(os.PathSeparator)) {
		t.Fatalf("java-analyzer binaryPath = %q, want strictly under %q", got, filepath.Join(expectedToolsDir, "java-analyzer"))
	}

	// 3. Switch to Debuggers tab -> java-debug must initially be Not Installed (ignoring sibling IDE)
	//    and show NativeIDEA's managed directory.
	settings.Clear("id:settings.languageServers.filter")
	settings.Press("id:settings.languageServers.tab.debuggers")
	settings.WaitFor("id:settings.languageServers.row.java-debug", uiWait)
	settings.Press("id:settings.languageServers.row.java-debug")
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	settings.WaitFor("id:settings.languageServers.managedDir", uiWait)
	if got := settings.Find("id:settings.languageServers.managedDir").Text; !strings.Contains(got, expectedToolsDir) {
		t.Fatalf("Debugger managedDir hint = %q, want it to contain NativeIDEA tools dir %q", got, expectedToolsDir)
	}
	if got := settings.Find("id:settings.languageServers.sourceValue").Text; got != "Not installed" {
		t.Fatalf("java-debug initial source = %q, want Not installed", got)
	}

	// Install java-debug via UI -> installs strictly into NativeIDEA's own managed dir
	// and wires NativeIDEA's own OSGi bundle JAR into JDT.LS.
	settings.Press("id:settings.languageServers.install")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.badge.java-debug") &&
			settings.Find("id:settings.languageServers.badge.java-debug").Text == "Installed"
	})
	if got := settings.Find("id:settings.languageServers.sourceValue").Text; got != "IDE-managed" {
		t.Fatalf("java-debug installed source = %q, want IDE-managed", got)
	}
	if got := settings.Find("id:settings.languageServers.binaryPathValue").Text; !strings.HasPrefix(got, filepath.Join(expectedToolsDir, "java-debug")+string(os.PathSeparator)) {
		t.Fatalf("java-debug binaryPath = %q, want strictly under %q", got, filepath.Join(expectedToolsDir, "java-debug"))
	}

	customAfter := readOnUI(app, func() lspSessionCustomization {
		return w.lspSessionCustomizationFor(w.project.Get(), lsp.ServerSpec{ID: "jdtls"})
	})
	bundles, ok := customAfter.InitOptions["bundles"].([]string)
	if !ok || len(bundles) != 1 || !strings.HasPrefix(bundles[0], filepath.Join(expectedToolsDir, "java-debug")+string(os.PathSeparator)) {
		t.Fatalf("jdtls InitOptions[bundles] = %#v, want strictly under %q", customAfter.InitOptions["bundles"], filepath.Join(expectedToolsDir, "java-debug"))
	}

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
