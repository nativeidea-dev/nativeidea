package workbench

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestStatusBarAllWidgetsInteractive(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "app.py", "def greet():\n    return 'hi'\n")

	var w *workbench
	app := startWelcomeFixture(t, func(value *workbench) {
		w = value
		openTrustedFixture(t, w, root)
	})

	app.WaitFor("id:folder-entries >> text:app.py", uiWait)
	app.DoublePress("id:folder-entries >> text:app.py")
	app.WaitFor("id:document-editor >> text:def greet", uiWait)

	const menu = "id:workbench-menu"

	// 1. Line Separator widget: LF -> CRLF and verify disk save writes \r\n.
	app.WaitFor("id:line-ending.status >> text:LF", uiWait)
	app.Press("id:line-ending.status")
	app.WaitFor(menu, uiWait)
	app.Press(menu + ` >> role:menuitemradio "CRLF - Windows (\r\n)"`)
	app.WaitFor("id:line-ending.status >> text:CRLF", uiWait)
	app.WaitUntil(uiWait, func() bool { return w.active.Get().dirty.Get() })
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool { return !w.active.Get().dirty.Get() && !w.active.Get().saving.Get() })
	diskEquals(t, filepath.Join(root, "app.py"), "def greet():\r\n    return 'hi'\r\n")

	// 2. Encoding widget: UTF-8 -> Add UTF-8 BOM updates status bar immediately.
	app.WaitFor("id:editor-encoding.status >> text:UTF-8", uiWait)
	app.Press("id:editor-encoding.status")
	app.WaitFor(menu, uiWait)
	app.Press(menu + ` >> role:menuitem "Add UTF-8 BOM"`)
	app.WaitFor("id:editor-encoding.status >> text:UTF-8 BOM", uiWait)
	app.Key("mod+s")
	app.WaitUntil(uiWait, func() bool { return !w.active.Get().dirty.Get() && !w.active.Get().saving.Get() })

	// 3. Indentation widget: 4 spaces -> Indent Size 2 -> Convert Indents to Tabs -> Configure Indents.
	app.WaitFor("id:editor-indentation.status >> text:4 spaces", uiWait)
	app.Press("id:editor-indentation.status")
	app.WaitFor(menu, uiWait)
	app.Press(menu + ` >> role:menuitemradio "Indent Size: 2"`)
	app.WaitFor("id:editor-indentation.status >> text:2 spaces", uiWait)

	app.Press("id:editor-indentation.status")
	app.WaitFor(menu, uiWait)
	app.Press(menu + ` >> role:menuitem "Convert Indents to Tabs"`)
	app.WaitFor("id:editor-indentation.status >> text:Tab (2)", uiWait)
	app.WaitUntil(uiWait, func() bool {
		return strings.Contains(w.active.Get().text, "\t\treturn 'hi'")
	})

	app.Press("id:editor-indentation.status")
	app.WaitFor(menu, uiWait)
	app.Press(menu + ` >> role:menuitem "Configure Indents for Python…"`)
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.codeStyle.python.useTab", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 4. Read-only lock toggle: unlock -> lock -> unlock.
	if w.active.Get().isReadOnly() {
		t.Fatal("app.py should start writable")
	}
	app.Press("id:editor-file-access")
	app.WaitUntil(uiWait, func() bool { return w.active.Get().isReadOnly() })
	// Verify line separator conversion is disabled while locked.
	app.Press("id:line-ending.status")
	app.WaitFor(menu, uiWait)
	if !app.Find(menu + ` >> role:menuitemradio "LF - Unix and macOS (\n)"`).Props.Disabled {
		t.Fatal("line separator switch should be disabled while buffer is locked read-only")
	}
	app.Key("Escape")
	app.WaitForGone(menu, uiWait)
	app.Press("id:editor-file-access")
	app.WaitUntil(uiWait, func() bool { return !w.active.Get().isReadOnly() })

	// 5. Line:Column status widget opens Go to Line dialog.
	app.Press("id:goto-line.status")
	app.WaitFor("id:goto-line", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:goto-line", uiWait)

	// 6. Vim status widget opens popup above status bar and toggles Vim mode.
	app.Press("id:vim.status")
	app.WaitFor(menu, uiWait)
	app.Press(menu + ` >> role:menuitemcheckbox "Vim"`)
	app.WaitFor("id:vim.status >> text:NORMAL", uiWait)
}

func TestLanguageServersRedesignFiltersAndBadges(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "pyproject.toml", "[project]\nname = 'demo'\n")
	writeSearchFixture(t, root, "app.py", "x = 1\n")

	binDir := t.TempDir()
	pathTools := map[string]string{
		"ruff": makeFakeExecutable(t, binDir, "ruff"),
	}
	mgr, _ := newTestToolchainFixture(t, pathTools)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.toolchain = mgr
		w.settingsPage = languageServersSettingsPage
		w.setProjectTrust(root, true, false)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1080, 720))

	app.Post(func() { w.openProject(root) })
	app.WaitFor("id:folder-entries >> text:app.py", uiWait)

	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.languageServers", uiWait)

	// Installed ruff shows semantic Installed badge (no mystery checkboxes in list).
	settings.WaitFor("id:settings.languageServers.badge.ruff", uiWait)
	if got := settings.Find("id:settings.languageServers.badge.ruff").Text; got != "Installed" {
		t.Fatalf("ruff badge = %q, want Installed", got)
	}
	// List should NOT render enable checkboxes for unselected servers.
	if settings.Exists("id:settings.languageServers.enable.basedpyright") &&
		settings.Exists("id:settings.languageServers.enable.vtsls") {
		t.Fatal("list pane should not render per-row enable checkboxes for every server")
	}

	// Filter tab: Installed shows ruff and hides uninstalled basedpyright.
	settings.Press("id:settings.languageServers.tab.installed")
	settings.WaitFor("id:settings.languageServers.row.ruff", uiWait)
	settings.WaitForGone("id:settings.languageServers.row.basedpyright", uiWait)

	// Filter tab: Project shows Python servers.
	settings.Press("id:settings.languageServers.tab.project")
	settings.WaitFor("id:settings.languageServers.row.ruff", uiWait)
	settings.WaitFor("id:settings.languageServers.row.basedpyright", uiWait)

	// Select ruff and confirm explicit detail enable toggle + Reset to Defaults work.
	settings.Press("id:settings.languageServers.row.ruff")
	settings.WaitFor("id:settings.languageServers.enable.ruff", uiWait)
	settings.Press("id:settings.languageServers.enable.ruff")
	settings.WaitFor("id:settings.languageServers.resetServer", uiWait)
	if got := settings.Find("id:settings.languageServers.badge.ruff").Text; got != "Disabled" {
		t.Fatalf("disabled ruff badge = %q, want Disabled", got)
	}
	settings.Press("id:settings.languageServers.resetServer")
	settings.WaitUntil(uiWait, func() bool {
		return settings.Find("id:settings.languageServers.enable.ruff").Props.Checked
	})

	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestGearMenuParity(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/demo\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))

	const gear = "id:appearance.menu"
	app.WaitFor(gear, uiWait)

	// 1. Run Anything from Gear menu.
	app.Press(gear)
	app.WaitFor("id:toolbar.runAnything.show", uiWait)
	app.Press("id:toolbar.runAnything.show")
	app.WaitFor("id:run-anything", uiWait)
	app.Key("Escape")
	app.WaitForGone("id:run-anything", uiWait)

	// 2. Project Structure from Gear menu.
	app.Press(gear)
	app.WaitFor("id:toolbar.file.projectStructure", uiWait)
	app.Press("id:toolbar.file.projectStructure")
	app.WaitFor("id:project-structure.dialog", uiWait)
	app.Press("id:project-structure.nav.modules")
	app.WaitFor("id:project-structure.dialog >> text:go.mod", uiWait)
	app.Press("id:project-structure.nav.sdks")
	app.Press("id:project-structure.ok")
	app.WaitForGone("id:project-structure.dialog", uiWait)

	// 3. Plugins… opens Settings directly on the Plugins page.
	app.Press(gear)
	app.WaitFor("id:toolbar.settings.plugins", uiWait)
	app.Press("id:toolbar.settings.plugins")
	settings := app.Surface("id:settings.window")
	settings.WaitFor("id:settings.plugins", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	// 4. Keymap submenu switches keymap live.
	app.Press(gear)
	app.Press("id:toolbar.keymap")
	app.WaitFor("id:toolbar.keymap.vscode-macos", uiWait)
	app.Press("id:toolbar.keymap.vscode-macos")
	app.WaitUntil(uiWait, func() bool {
		return selectedKeymapProfile(w.keymap.Get(), true) == keymapVSCodeMacOS
	})

	// 5. View Mode submenu toggles Presentation Mode live.
	app.Press(gear)
	app.Press("id:toolbar.view-mode")
	app.WaitFor("id:toolbar.view.presentationMode", uiWait)
	app.WaitFor("id:toolbar.editor.toggleZen", uiWait)
	app.WaitFor("id:toolbar.window.toggleFullScreen", uiWait)
	app.WaitFor("id:toolbar.view.zenMode", uiWait)
	app.Press("id:toolbar.view.presentationMode")
	app.WaitUntil(uiWait, func() bool { return w.presentationMode.Get() })
	app.WaitForGone("id:status-bar", uiWait)
	app.Post(func() { w.runAction(presentationModeActionID) })
	app.WaitUntil(uiWait, func() bool { return !w.presentationMode.Get() })
	app.WaitFor("id:status-bar", uiWait)

	// 6. Customize Main Toolbar toggles toolbar items & restores defaults.
	app.WaitFor("id:navigate.searchEverywhere", uiWait)
	app.Press(gear)
	app.Press("id:toolbar.customize")
	app.WaitFor("id:toolbar.customize.search", uiWait)
	app.Press("id:toolbar.customize.search")
	app.WaitForGone("id:navigate.searchEverywhere", uiWait)
	app.Press(gear)
	app.Press("id:toolbar.customize")
	app.Press("id:toolbar.customize.restore")
	app.WaitFor("id:navigate.searchEverywhere", uiWait)

	// 7. Check for Updates opens Settings › Updates.
	app.Press(gear)
	app.Press("id:toolbar.app.checkForUpdates")
	settings = app.Surface("id:settings.window")
	settings.WaitFor("id:settings.updates", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}
