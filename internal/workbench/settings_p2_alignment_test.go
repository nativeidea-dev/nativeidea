package workbench

import (
	"slices"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestSettingsP2PythonAndLanguageToolchainsAlignment(t *testing.T) {
	// 1. Python tree structure (EN & ZH-Hans): Dependencies split out, exact order, no Console.
	for _, tc := range []struct {
		locale string
		want   []string
	}{
		{"en", []string{"All Interpreters", "Dependencies", "Docstrings", "Testing", "Profiler", "Ruff", "Black formatter"}},
		{"zh-Hans", []string{"所有解释器", "依赖", "文档字符串", "测试", "性能分析器", "Ruff", "Black 格式化工具"}},
	} {
		items := settingsSections(locales.In(tc.locale), "", true, fileIconThemeSettings{}, actionCatalog{})
		lang := findSettingsTreeItem(items, "languages")
		if lang == nil {
			t.Fatalf("%s: Languages & Frameworks group missing", tc.locale)
		}
		// Language Servers must remain first under Languages & Frameworks.
		if len(lang.Children) == 0 || lang.Children[0].ID != languageServersSettingsPage {
			t.Fatalf("%s: first Languages & Frameworks child = %+v, want Language Servers", tc.locale, lang.Children)
		}
		py := findSettingsTreeItem(lang.Children, pythonSettingsPage)
		if py == nil {
			t.Fatalf("%s: Python node missing", tc.locale)
		}
		got := make([]string, len(py.Children))
		for i, c := range py.Children {
			got[i] = c.Label
		}
		if !slices.Equal(got, tc.want) {
			t.Fatalf("%s Python children = %v, want %v", tc.locale, got, tc.want)
		}
		if findSettingsTreeItem(py.Children, pythonConsoleSettingsPage) != nil {
			t.Fatalf("%s: Python > Console should be removed from tree", tc.locale)
		}
	}

	root := t.TempDir()
	writeSearchFixture(t, root, "main.py", "print('hello')\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1160, 760))
	app.WaitFor("id:folder-entries", uiWait)

	// 2. Python group overview page links directly to Dependencies.
	app.Post(func() { w.showSettingsPage(pythonSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.group."+pythonSettingsPage, uiWait)
	settings.Press("id:settings.group.link." + pythonDependenciesSettingsPage)
	settings.WaitFor("id:settings.python", uiWait)

	// 3. Python > Docstrings has only format selector (no preview/insertTypes).
	app.Post(func() { w.showSettingsPage(pythonDocstringsSettingsPage) })
	settings.WaitFor("id:settings.python.docstrings.format", uiWait)
	if settings.Exists("id:settings.python.docstrings.preview") || settings.Exists("id:settings.python.docstrings.insertTypes") {
		t.Fatal("Python > Docstrings should only show Documentation string format")
	}

	// 4. Python > Ruff & Black follow unified formatter template (path, provider, runOnSave, enabled languages).
	app.Post(func() { w.showSettingsPage(pythonRuffSettingsPage) })
	settings.WaitFor("id:settings.python.ruff.executable", uiWait)
	settings.WaitFor("id:settings.python.ruff.config", uiWait)
	settings.WaitFor("id:settings.python.ruff.provider", uiWait)
	settings.WaitFor("id:settings.python.ruff.runOnSave", uiWait)
	settings.WaitFor("id:settings.python.ruff.fixOnSave", uiWait)
	settings.WaitFor("id:settings.python.ruff.lang.python", uiWait)

	app.Post(func() { w.showSettingsPage(pythonBlackSettingsPage) })
	settings.WaitFor("id:settings.python.black.executable", uiWait)
	settings.WaitFor("id:settings.python.black.provider", uiWait)
	settings.WaitFor("id:settings.python.black.useOnSave", uiWait)
	settings.WaitFor("id:settings.python.black.lang.python", uiWait)

	// 5. TypeScript: streamlined to 3 rows (version + browse, memory limit, log).
	app.Post(func() { w.showSettingsPage(typescriptSettingsPage) })
	settings.WaitFor("id:settings.typescript.version", uiWait)
	settings.WaitFor("id:settings.typescript.version.browse", uiWait)
	settings.WaitFor("id:settings.typescript.memoryLimit", uiWait)
	settings.WaitFor("id:settings.typescript.log", uiWait)
	if settings.Exists("id:settings.typescript.enabled") || settings.Exists("id:settings.typescript.vueVersion") {
		t.Fatal("TypeScript page still renders trimmed controls")
	}

	// 6. Java: Project JDK + Language Server (Share JDT LS, JDK, JVM options).
	app.Post(func() { w.showSettingsPage(javaSettingsPage) })
	settings.WaitFor("id:settings.java.shareJdtls", uiWait)
	settings.WaitFor("id:settings.java.lspJdk", uiWait)
	settings.WaitFor("id:settings.java.jvmOptions", uiWait)
	if settings.Exists("id:settings.java.languageServer") || settings.Exists("id:settings.java.librarySources") {
		t.Fatal("Java page still renders trimmed Language Server selector or Library sources")
	}

	// 7. PHP: Language level, Include paths, Additional stubs, PHPStan, Run in target, PHP interpreter.
	app.Post(func() { w.showSettingsPage(phpSettingsPage) })
	settings.WaitFor("id:settings.php.languageLevel", uiWait)
	settings.WaitFor("id:settings.php.includePaths.input", uiWait)
	settings.WaitFor("id:settings.php.additionalStubs.input", uiWait)
	settings.WaitFor("id:settings.php.phpstanConfig", uiWait)
	settings.WaitFor("id:settings.php.runTarget", uiWait)
	settings.WaitFor("id:settings.php.interpreter", uiWait)
	if settings.Exists("id:settings.php.xdebugPort") || settings.Exists("id:settings.php.validate") {
		t.Fatal("PHP page still renders trimmed Xdebug/Validate controls")
	}

	// 8. JavaScript Runtime: Preferred runtime, Package manager, Node.js (interpreter + Run in target).
	app.Post(func() { w.showSettingsPage(jsRuntimeSettingsPage) })
	settings.WaitFor("id:settings.js.runtimeKind", uiWait)
	settings.WaitFor("id:settings.js.packageManager", uiWait)
	settings.WaitFor("id:settings.js.runtimePath", uiWait)
	settings.WaitFor("id:settings.js.runTarget", uiWait)
	if settings.Exists("id:settings.js.runtimePath.validate") || settings.Exists("id:settings.js.packageManagerPath") {
		t.Fatal("JavaScript Runtime page still renders trimmed controls")
	}

	// 9. JS Formatters (Prettier, oxfmt, Biome, dprint): unified template + enabled languages.
	for _, tc := range []struct {
		page   string
		prefix string
		langID string
	}{
		{prettierSettingsPage, "settings.prettier", "settings.prettier.lang.typescript"},
		{oxfmtSettingsPage, "settings.oxfmt", "settings.oxfmt.lang.javascript"},
		{biomeSettingsPage, "settings.biome", "settings.biome.lang.json"},
		{dprintSettingsPage, "settings.dprint", ""},
	} {
		app.Post(func() { w.showSettingsPage(tc.page) })
		settings.WaitFor("id:"+tc.prefix+".path", uiWait)
		settings.WaitFor("id:"+tc.prefix+".provider", uiWait)
		settings.WaitFor("id:"+tc.prefix+".runOnSave", uiWait)
		if tc.langID != "" {
			settings.WaitFor("id:"+tc.langID, uiWait)
		}
	}

	// 10. Streamlined 6 language pages (Flutter, Ruby, Swift, Zig, .NET, Rust).
	app.Post(func() { w.showSettingsPage(flutterDartSettingsPage) })
	settings.WaitFor("id:settings.flutterDart.flutterSDK", uiWait)
	if settings.Exists("id:settings.flutterDart.dartSDK") || settings.Exists("id:settings.flutterDart.enableDart") {
		t.Fatal("Flutter page still renders trimmed Dart/Pub sections")
	}

	app.Post(func() { w.showSettingsPage(rubySettingsPage) })
	settings.WaitFor("id:settings.ruby.interpreter", uiWait)
	if settings.Exists("id:settings.ruby.useBundleExec") || settings.Exists("id:settings.ruby.lspServer") {
		t.Fatal("Ruby page still renders trimmed Bundler/LSP sections")
	}

	app.Post(func() { w.showSettingsPage(swiftSettingsPage) })
	settings.WaitFor("id:settings.swift.toolchainPath", uiWait)
	if settings.Exists("id:settings.swift.detect") {
		t.Fatal("Swift page still renders trimmed sections")
	}

	app.Post(func() { w.showSettingsPage(zigSettingsPage) })
	settings.WaitFor("id:settings.zig.executable", uiWait)
	if settings.Exists("id:settings.zig.zlsPath") || settings.Exists("id:settings.zig.detect") {
		t.Fatal("Zig page still renders trimmed ZLS sections")
	}

	app.Post(func() { w.showSettingsPage(dotnetSettingsPage) })
	settings.WaitFor("id:settings.dotnet.sdkInUse", uiWait)
	settings.WaitFor("id:settings.dotnet.cliPath", uiWait)
	settings.WaitFor("id:settings.dotnet.installedSDKs.empty", uiWait)
	if settings.Exists("id:settings.dotnet.configuration") || settings.Exists("id:settings.dotnet.restoreOnLoad") {
		t.Fatal(".NET page still renders trimmed build/restore sections")
	}

	app.Post(func() { w.showSettingsPage(rustSettingsPage) })
	settings.WaitFor("id:settings.rust.toolchainLocation", uiWait)
	settings.WaitFor("id:settings.rust.stdlib", uiWait)
	settings.WaitFor("id:settings.rust.checkCommand", uiWait)
	settings.WaitFor("id:settings.rust.checkOnSave", uiWait)
	settings.WaitFor("id:settings.rust.rustfmtArgs", uiWait)
	if settings.Exists("id:settings.rust.analyzerPath") || settings.Exists("id:settings.rust.features") {
		t.Fatal("Rust page still renders trimmed analyzer sections")
	}

	// 11. Language Servers: grouped by language + Needs setup filter + Install all button.
	app.Post(func() { w.showSettingsPage(languageServersSettingsPage) })
	settings.WaitFor("id:settings.languageServers.languageGroup", uiWait)
	settings.WaitFor("id:settings.languageServers.needsSetup", uiWait)
	settings.WaitFor("id:settings.languageServers.installAll", uiWait)

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsP2GeneralVCSBuildToolsAndMinorAlignment(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1160, 760))
	app.WaitFor("id:folder-entries", uiWait)

	// 1. Appearance: Get more themes... link navigates to Plugins; Project color strength slider + numeric input.
	app.Post(func() { w.showSettingsPage(appearanceSettingsPage) })
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.appearance.theme.getMore", uiWait)
	settings.WaitFor("id:settings.appearance.projectColorStrength.slider", uiWait)
	settings.Press("id:settings.appearance.theme.getMore")
	settings.WaitFor("id:settings.plugins.tab.installed", uiWait)

	// 2. Keymap: NetBeans (macOS) & NetBeans (Windows & Linux) presets exist.
	if !knownKeymapProfile(keymapNetBeansMacOS) || !knownKeymapProfile(keymapNetBeansWindows) {
		t.Fatalf("missing NetBeans keymap presets: macos=%v windows=%v", knownKeymapProfile(keymapNetBeansMacOS), knownKeymapProfile(keymapNetBeansWindows))
	}
	if len(keymapPresetBindings[keymapNetBeansMacOS]) == 0 || len(keymapPresetBindings[keymapNetBeansWindows]) == 0 {
		t.Fatal("NetBeans keymap preset bindings should be non-empty")
	}

	// 3. Git: Passwords section with Forget button, no Worktrees section.
	app.Post(func() { _ = w.gitCredentialHosts.Set([]string{"github.com"}) })
	app.Post(func() { w.showSettingsPage(gitSettingsPage) })
	settings.WaitFor("id:settings.git.passwords.row.0", uiWait)
	if settings.Exists("id:settings.git.worktreeSetupCommand") {
		t.Fatal("Git settings still renders trimmed Worktrees section")
	}
	settings.Press("id:settings.git.passwords.forget.0")
	settings.WaitFor("id:settings.git.passwords.empty", uiWait)

	// 4. GitHub: Account + Pull Requests, no Use GitHub CLI checkbox or Enterprise form.
	app.Post(func() { w.showSettingsPage(githubSettingsPage) })
	settings.WaitFor("id:settings.github.projectAccount", uiWait)
	settings.WaitFor("id:settings.github.autoMarkViewed", uiWait)
	if settings.Exists("id:settings.github.useGHCLI") || settings.Exists("id:settings.github.enterpriseHost") {
		t.Fatal("GitHub settings still renders trimmed Use GitHub CLI or Enterprise controls")
	}

	// 5. Subversion: positive Enable interactive mode, no Trust server certificate.
	app.Post(func() { w.showSettingsPage(svnSettingsPage) })
	settings.WaitFor("id:settings.svn.interactive", uiWait)
	if settings.Exists("id:settings.svn.trustServerCert") {
		t.Fatal("Subversion settings still renders trimmed Trust server certificate checkbox")
	}

	// 6. CMake: Cache variables section (Show advanced + add/remove cache vars).
	app.Post(func() { w.showSettingsPage(cmakeSettingsPage) })
	settings.WaitFor("id:settings.cmake.add", uiWait)
	settings.Press("id:settings.cmake.add")
	settings.WaitFor("id:settings.cmake.cache", uiWait)
	settings.WaitFor("id:settings.cmake.cache.showAdvanced", uiWait)
	settings.Type("id:settings.cmake.cache.newName", "CMAKE_CXX_STANDARD")
	settings.Type("id:settings.cmake.cache.newValue", "20")
	settings.Press("id:settings.cmake.cache.add")
	settings.WaitFor("id:settings.cmake.cache.row.0", uiWait)
	settings.Press("id:settings.cmake.cache.remove.0")
	settings.WaitFor("id:settings.cmake.cache.empty", uiWait)

	// 7. Run Targets: WSL target type + PHP interpreter + SSH Browse button.
	app.Post(func() { w.showSettingsPage(runTargetsSettingsPage) })
	settings.WaitFor("id:settings.runTargets.add", uiWait)
	settings.Press("id:settings.runTargets.add")
	settings.WaitFor("id:settings.runTargets.php", uiWait)
	settings.WaitFor("id:settings.runTargets.projectFolder.browse", uiWait)
	settings.Press("id:settings.runTargets.type")
	settings.WaitFor(`role:option "WSL"`, uiWait)
	settings.Press(`role:option "WSL"`)
	settings.WaitFor("id:settings.runTargets.wslDistro", uiWait)

	// 8. SSH Configurations: top-bottom layout (list above form), inline Host & Port:, OpenSSH placeholder.
	app.Post(func() { w.showSettingsPage(sshSettingsPage) })
	settings.WaitFor("id:settings.ssh.add", uiWait)
	settings.Press("id:settings.ssh.add")
	listBounds := settings.WaitFor("id:settings.ssh.list", uiWait).Bounds()
	formBounds := settings.WaitFor("id:settings.ssh.form", uiWait).Bounds()
	if formBounds.Origin.Y < listBounds.Origin.Y+listBounds.Size.Height-1 {
		t.Fatalf("SSH layout should be top-bottom: list=%+v form=%+v", listBounds, formBounds)
	}
	hostBounds := settings.WaitFor("id:settings.ssh.host", uiWait).Bounds()
	portBounds := settings.WaitFor("id:settings.ssh.port", uiWait).Bounds()
	if portBounds.Origin.X <= hostBounds.Origin.X {
		t.Fatalf("SSH Host and Port should be inline: host=%+v port=%+v", hostBounds, portBounds)
	}
	settings.Press("id:settings.ssh.authentication")
	settings.Press(`role:option "OpenSSH config and authentication agent"`)
	userInput := settings.WaitFor("id:settings.ssh.user", uiWait)
	if !strings.Contains(userInput.Input.Placeholder, "~/.ssh/config") {
		t.Fatalf("SSH OpenSSH username placeholder = %q, want ~/.ssh/config hint", userInput.Input.Placeholder)
	}

	// 9. Minor polish items: System Settings Open project in order & Actions on Save order.
	app.Post(func() { w.showSettingsPage(systemSettingsPage) })
	before := func(a, b core.Bounds) bool {
		if a.Origin.Y != b.Origin.Y {
			return a.Origin.Y < b.Origin.Y
		}
		return a.Origin.X < b.Origin.X
	}
	newWinB := settings.WaitFor("id:settings.system.openIn."+string(openProjectNew), uiWait).Bounds()
	curWinB := settings.WaitFor("id:settings.system.openIn."+string(openProjectCurrent), uiWait).Bounds()
	newTabB := settings.WaitFor("id:settings.system.openIn."+string(openProjectTab), uiWait).Bounds()
	askB := settings.WaitFor("id:settings.system.openIn."+string(openProjectAsk), uiWait).Bounds()
	if !(before(newWinB, curWinB) && before(curWinB, newTabB) && before(newTabB, askB)) {
		t.Fatalf("System Settings Open project in order wrong: newWin=%+v curWin=%+v newTab=%+v ask=%+v", newWinB, curWinB, newTabB, askB)
	}

	app.Post(func() { w.showSettingsPage(saveActionsSettingsPage) })
	rearrangeY := settings.WaitFor("id:settings.saveActions.row.rearrange", uiWait).Bounds().Origin.Y
	cleanupY := settings.WaitFor("id:settings.saveActions.row.cleanup", uiWait).Bounds().Origin.Y
	if !(rearrangeY < cleanupY) {
		t.Fatalf("Actions on Save order wrong: rearrangeY=%v should be before cleanupY=%v", rearrangeY, cleanupY)
	}

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
