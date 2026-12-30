package workbench

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	dapclient "github.com/nativeidea-dev/nativeidea/internal/dap"
	"github.com/nativeidea-dev/nativeidea/internal/toolchain"
	"github.com/nativeidea-dev/nativeidea/locales"
)

type stubDebuggerReleaseProvider struct {
	version string
	asset   toolchain.ReleaseAsset
}

func (p *stubDebuggerReleaseProvider) LatestRelease(_ context.Context, _ toolchain.ToolSpec) (toolchain.ReleaseInfo, error) {
	asset := p.asset
	return toolchain.ReleaseInfo{
		Version: p.version,
		Asset:   &asset,
	}, nil
}

func TestLanguagesFrameworksTreeAndLanguageServersFirst(t *testing.T) {
	enSections := settingsSections(locales.In("en"), "", true, fileIconThemeSettings{}, actionCatalog{})
	zhSections := settingsSections(locales.In("zh-Hans"), "", true, fileIconThemeSettings{}, actionCatalog{})

	enLang := findSettingsTreeItem(enSections, "languages")
	zhLang := findSettingsTreeItem(zhSections, "languages")
	if enLang == nil || zhLang == nil {
		t.Fatal("Languages & Frameworks section is missing")
	}
	if enLang.Label != "Languages & Frameworks" {
		t.Fatalf("EN Languages & Frameworks label = %q", enLang.Label)
	}
	if zhLang.Label != "语言和框架" {
		t.Fatalf("zh-Hans Languages & Frameworks label = %q, want 语言和框架", zhLang.Label)
	}

	wantIDs := []string{
		languageServersSettingsPage,
		dotnetSettingsPage,
		flutterDartSettingsPage,
		goSettingsPage,
		javaSettingsPage,
		jsRuntimeSettingsPage,
		markdownSettingsPage,
		jsonSchemaMappingsSettingsPage,
		pythonSettingsPage,
		phpSettingsPage,
		prettierSettingsPage,
		oxfmtSettingsPage,
		biomeSettingsPage,
		dprintSettingsPage,
		rubySettingsPage,
		rustSettingsPage,
		swiftSettingsPage,
		typescriptSettingsPage,
		zigSettingsPage,
	}
	gotIDs := make([]string, len(enLang.Children))
	gotZH := make([]string, len(zhLang.Children))
	for i := range enLang.Children {
		gotIDs[i] = enLang.Children[i].ID
		gotZH[i] = zhLang.Children[i].Label
	}
	if !slices.Equal(gotIDs, wantIDs) {
		t.Fatalf("Languages & Frameworks child IDs =\n  got:  %v\n  want: %v", gotIDs, wantIDs)
	}

	wantZH := []string{
		"语言服务器",
		".NET",
		"Flutter",
		"Go",
		"Java",
		"JavaScript 运行时",
		"Markdown",
		"JSON Schema 映射",
		"Python",
		"PHP",
		"Prettier",
		"oxfmt",
		"Biome",
		"dprint",
		"Ruby 语言",
		"Rust",
		"Swift",
		"TypeScript",
		"Zig",
	}
	if !slices.Equal(gotZH, wantZH) {
		t.Fatalf("zh-Hans Languages & Frameworks labels =\n  got:  %v\n  want: %v", gotZH, wantZH)
	}

	// JavaScript Runtime must be a flat leaf (Prettier/oxfmt/Biome/dprint are top-level siblings).
	jsNode := findSettingsTreeItem(enLang.Children, jsRuntimeSettingsPage)
	if jsNode == nil || len(jsNode.Children) != 0 || jsNode.Label != "JavaScript Runtime" {
		t.Fatalf("JavaScript Runtime node = %#v, want flat leaf labeled JavaScript Runtime", jsNode)
	}

	// Python subpages follow expected naming and order.
	pyNode := findSettingsTreeItem(zhLang.Children, pythonSettingsPage)
	if pyNode == nil {
		t.Fatal("Python node missing")
	}
	gotPyZH := make([]string, len(pyNode.Children))
	for i, c := range pyNode.Children {
		gotPyZH[i] = c.Label
	}
	wantPyZH := []string{"所有解释器", "依赖", "文档字符串", "测试", "性能分析器", "Ruff", "Black 格式化工具"}
	if !slices.Equal(gotPyZH, wantPyZH) {
		t.Fatalf("zh-Hans Python children = %v, want %v", gotPyZH, wantPyZH)
	}

	// Deferred SQL/Database pages must NOT appear.
	if findSettingsTreeItem(enLang.Children, schemasAndDTDsSettingsPage) != nil {
		t.Fatal("Schemas and DTDs wrapper should not appear in Languages & Frameworks default tree")
	}

	// Extra hidden language/framework pages should not appear even in search, while Schemas and DTDs aliases route to JSON Schema Mappings.
	for _, tc := range []struct {
		locale, query, pageID string
	}{
		{"en", "clangd", cppSettingsPage},
		{"zh-Hans", "C / C++", cppSettingsPage},
		{"en", "ktfmt", kotlinSettingsPage},
		{"en", "Rails root", railsFrameworkSettingsPage},
		{"en", "Template prefix", thymeleafFrameworkSettingsPage},
		{"en", "Feature directories", cucumberFrameworkSettingsPage},
	} {
		items := settingsSections(locales.In(tc.locale), tc.query, true, fileIconThemeSettings{}, actionCatalog{})
		if settingsContainsPage(items, tc.pageID) {
			t.Fatalf("search (%s, %q) unexpectedly returned removed hidden page %s", tc.locale, tc.query, tc.pageID)
		}
	}
	if items := settingsSections(locales.In("en"), "Schemas and DTDs", true, fileIconThemeSettings{}, actionCatalog{}); !settingsContainsPage(items, jsonSchemaMappingsSettingsPage) {
		t.Fatal("search (en, Schemas and DTDs) did not find JSON Schema Mappings")
	}
}

func TestDebuggerSettingsSearchInstallUpdateUninstallAndCustomPath(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX shell stub scripts require a Unix-like host")
	}
	for _, tc := range []struct {
		locale, query string
	}{
		{"en", "dlv"},
		{"en", "debugpy"},
		{"en", "codelldb"},
		{"en", "netcoredbg"},
		{"zh-Hans", "调试器"},
		{"zh-Hans", "安装调试器"},
	} {
		items := settingsSections(locales.In(tc.locale), tc.query, true, fileIconThemeSettings{}, actionCatalog{})
		if !settingsContainsPage(items, languageServersSettingsPage) {
			t.Fatalf("search (%s, %q) did not find %s", tc.locale, tc.query, languageServersSettingsPage)
		}
	}

	// Prepare fake downloadable debug adapter binary over httptest.
	v1Bytes := []byte("#!/bin/sh\necho 'dlv 1.0.0'\n")
	v2Bytes := []byte("#!/bin/sh\necho 'dlv 2.0.0'\n")
	sum1 := sha256.Sum256(v1Bytes)
	sum2 := sha256.Sum256(v2Bytes)
	srv := httptest.NewServer(http.HandlerFunc(func(rw http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/dlv":
			_, _ = rw.Write(v1Bytes)
		case "/v2/dlv":
			_, _ = rw.Write(v2Bytes)
		default:
			http.NotFound(rw, r)
		}
	}))
	defer srv.Close()

	provider := &stubDebuggerReleaseProvider{
		version: "v1.0.0",
		asset: toolchain.ReleaseAsset{
			Version:    "v1.0.0",
			URL:        srv.URL + "/v1/dlv",
			SHA256:     hex.EncodeToString(sum1[:]),
			Format:     toolchain.ArchiveRaw,
			BinaryName: "dlv",
		},
	}

	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	toolsRoot := t.TempDir()
	customDir := t.TempDir()
	customBin := filepath.Join(customDir, "custom-dlv")
	if err := os.WriteFile(customBin, []byte("#!/bin/sh\necho custom\n"), 0o755); err != nil {
		t.Fatal(err)
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.toolchain = toolchain.NewManager(
			toolsRoot,
			toolchain.WithHTTPClient(srv.Client()),
			toolchain.WithAllowedDownloadHosts(srv.URL),
			toolchain.WithReleaseProvider(provider),
			toolchain.WithLookPath(func(string) (string, error) { return "", os.ErrNotExist }),
		)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 740))

	// 1. Open Debugger page directly and confirm layout:
	// strictly the 7 canonical sections, ZERO embedded adapters installer list or dead Dart/Flutter DAP row.
	app.Post(func() { w.showSettingsPage(debuggerSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:build.debugger", uiWait)
	settings.WaitFor("id:settings.debugger.showOnBreakpoint", uiWait)
	if settings.Exists("id:settings.debugger.list") || settings.Exists("id:settings.debugger.row.dart-debug") {
		t.Fatal("Debugger page must not render embedded adapter installer rows")
	}

	// 2. Switch to Languages & Frameworks › Language Servers › Debuggers tab.
	app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
	settings.WaitFor("id:settings.languageServers", uiWait)
	settings.WaitFor("id:settings.languageServers.tab.debuggers", uiWait)
	settings.Press("id:settings.languageServers.tab.debuggers")
	settings.WaitFor("id:settings.languageServers.row.dlv", uiWait)
	settings.WaitFor("id:settings.languageServers.row.debugpy", uiWait)
	settings.WaitFor("id:settings.languageServers.row.netcoredbg", uiWait)
	if settings.Exists("id:settings.languageServers.row.dart-debug") {
		t.Fatal("non-installable Dart / Flutter DAP row must not appear in Debuggers list")
	}

	// Verify EVERY standalone debugger row has ManagedInstallable=true (zero dead rows).
	for _, entry := range managedDebuggerEntries() {
		if !entry.ManagedInstallable {
			t.Fatalf("debugger entry %q is not managed-installable", entry.ToolID)
		}
	}

	// Select dlv and verify initial badge is Not Installed and one-click Install installs directly into NativeIDEA managed dir.
	settings.Press("id:settings.languageServers.row.dlv")
	settings.WaitFor("id:settings.languageServers.install", uiWait)
	if got := settings.Find("id:settings.languageServers.badge.dlv").Text; got != "Not Installed" {
		t.Fatalf("initial dlv badge = %q, want Not Installed", got)
	}
	settings.Press("id:settings.languageServers.install")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.badge.dlv") && settings.Find("id:settings.languageServers.badge.dlv").Text == "Installed"
	})
	settings.WaitFor("id:settings.languageServers.uninstall", uiWait)
	if !strings.HasPrefix(settings.Find("id:settings.languageServers.binaryPathValue").Text, filepath.Join(toolsRoot, "tools", "dlv")) {
		t.Fatalf("installed dlv path = %q, expected under NativeIDEA managed tools dir", settings.Find("id:settings.languageServers.binaryPathValue").Text)
	}

	// Simulate newer release -> Check for Updates -> update badge -> Update -> v2.0.0.
	provider.version = "v2.0.0"
	provider.asset = toolchain.ReleaseAsset{
		Version:    "v2.0.0",
		URL:        srv.URL + "/v2/dlv",
		SHA256:     hex.EncodeToString(sum2[:]),
		Format:     toolchain.ArchiveRaw,
		BinaryName: "dlv",
	}
	settings.Press("id:settings.languageServers.checkUpdates")
	settings.WaitFor("id:settings.languageServers.updateBadge.dlv", uiWait)
	settings.WaitFor("id:settings.languageServers.update", uiWait)
	settings.Press("id:settings.languageServers.update")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.versionValue") &&
			settings.Find("id:settings.languageServers.versionValue").Text == "v2.0.0" &&
			strings.Contains(settings.Find("id:settings.languageServers.binaryPathValue").Text, "v2.0.0")
	})

	// Uninstall removes managed installation cleanly.
	settings.Press("id:settings.languageServers.uninstall")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Exists("id:settings.languageServers.badge.dlv") && settings.Find("id:settings.languageServers.badge.dlv").Text == "Not Installed"
	})
	settings.WaitFor("id:settings.languageServers.install", uiWait)

	// Filter input narrows debuggers cleanly.
	settings.Type("id:settings.languageServers.filter", "netcoredbg")
	settings.WaitFor("id:settings.languageServers.row.netcoredbg", uiWait)
	settings.WaitForGone("id:settings.languageServers.row.dlv", uiWait)
	settings.Clear("id:settings.languageServers.filter")
	settings.WaitFor("id:settings.languageServers.row.dlv", uiWait)

	// Custom executable path override: Apply persists and resolveDAPAdapterBinary respects it.
	settings.Press("id:settings.languageServers.row.netcoredbg")
	settings.WaitFor("id:settings.languageServers.customPath", uiWait)
	settings.Type("id:settings.languageServers.customPath", customBin)
	settings.Press("id:settings.apply")
	if !settings.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left debugger custom path pending")
	}

	app.WaitUntil(uiWait, func() bool {
		spec, ok := w.debugAdapterRegistry().ByID("netcoredbg")
		if !ok {
			return false
		}
		bin, _, _ := w.resolveDAPAdapterBinary(root, spec, goRunConfig{TypeID: "dotnet-project"})
		return bin == customBin
	})

	// Verify schemasAndDTDsSettingsPage redirects cleanly to JSON Schema Mappings.
	app.Post(func() { w.showSettingsPage(schemasAndDTDsSettingsPage) })
	settings.WaitFor("id:settings.jsonSchemas", uiWait)

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestMissingDebugAdapterNotificationOffersInstallAndConfigure(t *testing.T) {
	root := t.TempDir()
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 720))
	waitProjectOpen(t, app, w)

	app.Post(func() {
		spec, ok := w.debugAdapterRegistry().ByID("netcoredbg")
		if !ok {
			t.Fatal("netcoredbg spec missing")
		}
		w.notifyMissingDebugAdapter(w.project.Get(), &dapclient.MissingAdapterError{
			Spec:        spec,
			BinaryNames: []string{"netcoredbg"},
		})
	})

	app.WaitFor("id:dap.missing.install", uiWait)
	app.WaitFor("id:dap.missing.settings", uiWait)

	// Clicking Configure Debugger… opens Settings › Language Servers with netcoredbg selected.
	app.Press("id:dap.missing.settings")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)
	settings.WaitFor("id:settings.languageServers.row.netcoredbg", uiWait)
	settings.WaitUntil(uiWait, func() bool {
		return w.settings != nil && w.settings.languageServerSelected.GetUntracked() == "netcoredbg"
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestDebuggerSettingsDefaultsSearchApplyCancelResetAndScopes(t *testing.T) {
	// 1. Verify legacy persisted JSON inherits defaults for new fields.
	var decoded debuggerGeneralPreferences
	if err := json.Unmarshal([]byte(`{"showOnBreakpoint":false}`), &decoded); err != nil {
		t.Fatalf("UnmarshalJSON failed: %v", err)
	}
	if decoded.ShowOnBreakpoint {
		t.Fatal("legacy showOnBreakpoint=false was overwritten")
	}
	if decoded.HotSwapAfterCompile != debuggerHotSwapAsk || !decoded.FlutterHotReloadOnSave ||
		!decoded.RunToCursorInlay || decoded.BuiltInServerPort != defaultBuiltInServerPort {
		t.Fatalf("legacy decode did not apply expected defaults: %+v", decoded)
	}

	// 2. Verify Settings search in EN and zh-Hans matches all Debugger options.
	for _, tc := range []struct {
		locale, query string
	}{
		{"en", "HotSwap"},
		{"en", "Reload classes after compilation"},
		{"en", "dev server"},
		{"en", "Hot reload on save"},
		{"en", "Built-in Server"},
		{"en", "63342"},
		{"en", "GDB executable"},
		{"en", "LLDB DAP executable"},
		{"zh-Hans", "编译后重新加载类"},
		{"zh-Hans", "在浏览器中调试开发服务器的页面"},
		{"zh-Hans", "保存时热重载"},
		{"zh-Hans", "内置服务器"},
		{"zh-Hans", "GDB 可执行文件"},
		{"zh-Hans", "LLDB DAP 可执行文件"},
	} {
		items := settingsSections(locales.In(tc.locale), tc.query, true, fileIconThemeSettings{}, actionCatalog{})
		if !settingsContainsPage(items, debuggerSettingsPage) {
			t.Fatalf("search (%s, %q) did not find %s", tc.locale, tc.query, debuggerSettingsPage)
		}
	}

	// 3. Exercise all controls, Cancel, Apply, Global/Project scopes, and Reset.
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1020, 760))
	waitProjectOpen(t, app, w)

	open := func() *nsgotest.Surface {
		app.Post(func() { w.showSettingsPage(debuggerSettingsPage) })
		s := app.Surface("id:settings.window")
		s.WaitFor("id:settings.debugger.showOnBreakpoint", uiWait)
		return s
	}

	s := open()
	// Check exact initial defaults.
	if !s.Find("id:settings.debugger.showOnBreakpoint").Props.Checked ||
		s.Find("id:settings.debugger.focusAppOnBreakpoint").Props.Checked ||
		s.Find("id:settings.debugger.hideOnTermination").Props.Checked ||
		s.Find("id:settings.debugger.debugServerPage").Props.Checked ||
		!s.Find("id:settings.debugger.flutterHotReloadOnSave").Props.Checked ||
		s.Find("id:settings.debugger.breakpointsAnyFile").Props.Checked ||
		!s.Find("id:settings.debugger.runToCursorInlay").Props.Checked {
		t.Fatal("initial checkbox defaults do not match expected values")
	}
	if !s.Exists("id:settings.debugger.hotSwapAfterCompile >> text:Ask") {
		t.Fatal("default HotSwap policy is not Ask")
	}
	if got := s.Find("id:settings.debugger.builtInServerPort >> role:spinbutton").Props.Value.Text; got != "63342" {
		t.Fatalf("default Built-in Server port = %q, want 63342", got)
	}

	// Edit in draft and press Cancel -> nothing persisted.
	s.Press("id:settings.debugger.hideOnTermination")
	s.Press("id:settings.debugger.debugServerPage")
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if prefs := w.effectiveDebuggerGeneralPreferences(root); prefs.HideOnTermination || prefs.DebugServerPage {
		t.Fatalf("Cancel persisted debugger draft: %+v", prefs)
	}

	// Reopen, edit in project scope, and Apply.
	s = open()
	s.Press("id:settings.debugger.showOnBreakpoint")
	s.Press("id:settings.debugger.focusAppOnBreakpoint")
	s.Press("id:settings.debugger.hideOnTermination")
	s.Press("id:settings.debugger.hotSwapAfterCompile")
	s.WaitFor("id:"+popupMenuID+" >> label:Always", uiWait)
	s.Press("id:" + popupMenuID + " >> label:Always")
	s.Press("id:settings.debugger.debugServerPage")
	s.Press("id:settings.debugger.flutterHotReloadOnSave")
	s.Press("id:settings.debugger.breakpointsAnyFile")
	s.Press("id:settings.debugger.runToCursorInlay")
	s.ScrollIntoView("id:settings.debugger.builtInServerPort")
	replaceNumberSetting(s, "id:settings.debugger.builtInServerPort >> role:spinbutton", 63399)
	s.ScrollIntoView("id:settings.debugger.gdbExecutable")
	s.Type("id:settings.debugger.gdbExecutable", "/opt/bin/gdb")
	s.Type("id:settings.debugger.lldbDapExecutable", "/opt/bin/lldb-dap")
	s.Press("id:settings.apply")
	if !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Apply left debugger settings dirty")
	}

	projPrefs := w.effectiveDebuggerGeneralPreferences(root)
	if projPrefs.ShowOnBreakpoint || !projPrefs.FocusAppOnBreakpoint || !projPrefs.HideOnTermination ||
		projPrefs.HotSwapAfterCompile != debuggerHotSwapAlways || !projPrefs.DebugServerPage ||
		projPrefs.FlutterHotReloadOnSave || !projPrefs.BreakpointsAnyFile || projPrefs.RunToCursorInlay ||
		projPrefs.BuiltInServerPort != 63399 || projPrefs.GDBExecutable != "/opt/bin/gdb" ||
		projPrefs.LLDBDAPExecutable != "/opt/bin/lldb-dap" {
		t.Fatalf("project debugger prefs not persisted accurately: %+v", projPrefs)
	}

	// Other project still sees unmodified global defaults.
	otherPrefs := w.effectiveDebuggerGeneralPreferences("another-project")
	if !otherPrefs.ShowOnBreakpoint || otherPrefs.HotSwapAfterCompile != debuggerHotSwapAsk ||
		otherPrefs.BuiltInServerPort != defaultBuiltInServerPort || otherPrefs.GDBExecutable != "" {
		t.Fatalf("project override leaked into global prefs: %+v", otherPrefs)
	}

	// Switch to Global scope, change HotSwap to Never, Apply -> other projects get Never, current project keeps Always.
	s.Press("id:settings.debugger.global")
	s.ScrollIntoView("id:settings.debugger.hotSwapAfterCompile")
	if !s.Exists("id:settings.debugger.hotSwapAfterCompile >> text:Ask") {
		t.Fatal("Global HotSwap policy is not Ask")
	}
	s.Press("id:settings.debugger.hotSwapAfterCompile")
	s.WaitFor("id:"+popupMenuID+" >> label:Never", uiWait)
	s.Press("id:" + popupMenuID + " >> label:Never")
	s.Press("id:settings.apply")
	if got := w.effectiveDebuggerGeneralPreferences("another-project").HotSwapAfterCompile; got != debuggerHotSwapNever {
		t.Fatalf("global HotSwap = %q, want never", got)
	}
	if got := w.effectiveDebuggerGeneralPreferences(root).HotSwapAfterCompile; got != debuggerHotSwapAlways {
		t.Fatalf("global change overwrote project HotSwap: got %q, want always", got)
	}

	// Switch back to Project scope, dirty a checkbox, press Reset -> reverts to saved project state cleanly.
	s.Press("id:settings.debugger.project")
	s.ScrollIntoView("id:settings.debugger.debugServerPage")
	s.Press("id:settings.debugger.debugServerPage")
	if s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("dirtying debugServerPage did not enable Apply")
	}
	s.Press("id:settings.reset")
	if !s.Find("id:settings.debugger.debugServerPage").Props.Checked || !s.Find("id:settings.apply").Props.Disabled {
		t.Fatal("Reset did not restore saved project debugger preferences")
	}
	s.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestDebuggerGeneralPreferencesRuntimeWiring(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX executable script fixture requires a Unix-like host")
	}
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, root, "notes.txt", "plain text line 1\nplain text line 2\n")

	binDir := t.TempDir()
	fakeGDB := filepath.Join(binDir, "custom-gdb")
	fakeLLDB := filepath.Join(binDir, "custom-lldb-dap")
	for _, p := range []string{fakeGDB, fakeLLDB} {
		if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 0\n"), 0o755); err != nil {
			t.Fatal(err)
		}
	}

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 680))
	waitProjectOpen(t, app, w)

	// 1. BreakpointsAnyFile=false blocks notes.txt, allows main.go.
	app.Post(func() {
		tree := w.project.Get()
		w.toggleGoBreakpointAt(tree, "notes.txt", 0)
		w.toggleGoBreakpointAt(tree, "main.go", 2)
	})
	app.WaitUntil(uiWait, func() bool {
		files := w.breakpoints.Get()[root]
		return len(files["main.go"]) == 1 && len(files["notes.txt"]) == 0
	})

	// 2. Enabling BreakpointsAnyFile allows notes.txt, and disabling still allows removing existing breakpoint.
	app.Post(func() {
		settings := cloneDebuggerGeneralSettings(w.debuggerGeneral.Get())
		settings.Global.BreakpointsAnyFile = true
		_ = w.debuggerGeneral.Set(settings)
		w.toggleGoBreakpointAt(w.project.Get(), "notes.txt", 0)
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.breakpoints.Get()[root]["notes.txt"]) == 1
	})
	app.Post(func() {
		settings := cloneDebuggerGeneralSettings(w.debuggerGeneral.Get())
		settings.Global.BreakpointsAnyFile = false
		_ = w.debuggerGeneral.Set(settings)
		w.toggleGoBreakpointAt(w.project.Get(), "notes.txt", 0)
	})
	app.WaitUntil(uiWait, func() bool {
		return len(w.breakpoints.Get()[root]["notes.txt"]) == 0
	})

	// 3. C/C++ GDBExecutable and LLDDDAPExecutable wire into resolveDAPAdapterBinary.
	app.Post(func() {
		settings := cloneDebuggerGeneralSettings(w.debuggerGeneral.Get())
		settings.Global.LLDBDAPExecutable = fakeLLDB
		settings.Global.GDBExecutable = fakeGDB
		_ = w.debuggerGeneral.Set(settings)
	})
	app.WaitUntil(uiWait, func() bool {
		spec, ok := w.debugAdapterRegistry().ByID("cpp-codelldb")
		if !ok {
			return false
		}
		bin, _, missing := w.resolveDAPAdapterBinary(root, spec, goRunConfig{TypeID: "cpp-native"})
		return missing == nil && bin == fakeLLDB
	})
	app.Post(func() {
		settings := cloneDebuggerGeneralSettings(w.debuggerGeneral.Get())
		settings.Global.LLDBDAPExecutable = ""
		settings.Global.GDBExecutable = fakeGDB
		_ = w.debuggerGeneral.Set(settings)
	})
	app.WaitUntil(uiWait, func() bool {
		spec, ok := w.debugAdapterRegistry().ByID("cpp-codelldb")
		if !ok {
			return false
		}
		bin, args, missing := w.resolveDAPAdapterBinary(root, spec, goRunConfig{TypeID: "cpp-native"})
		return missing == nil && bin == fakeGDB && slices.Equal(args, []string{"--interpreter=dap"})
	})

	// 4. HideOnTermination hides debug dock when no active debug tabs remain.
	app.Post(func() {
		tree := w.project.Get()
		tree.docks.show(debugPaneID)
		w.handleDebugSessionTerminated(tree)
	})
	app.WaitUntil(uiWait, func() bool {
		return w.project.Get().docks.visible(debugPaneID)
	})
	app.Post(func() {
		settings := cloneDebuggerGeneralSettings(w.debuggerGeneral.Get())
		settings.Global.HideOnTermination = true
		_ = w.debuggerGeneral.Set(settings)
		w.handleDebugSessionTerminated(w.project.Get())
	})
	app.WaitUntil(uiWait, func() bool {
		return !w.project.Get().docks.visible(debugPaneID)
	})
}
