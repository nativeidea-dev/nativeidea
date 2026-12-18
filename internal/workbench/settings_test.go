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

func TestWelcomeSettingsPresentation(t *testing.T) {
	const (
		window   = "id:settings.window"
		dialog   = "id:settings.dialog"
		page     = "id:settings.appearance"
		separate = "id:settings.appearance.separateWindow"
	)
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem Settings…")
	settings := app.Surface(window)
	cfg := settings.Config()
	if cfg.Width != 980 || cfg.Height != 720 {
		t.Fatalf("Settings window = %v, want 980 × 720", cfg)
	}
	settings.WaitFor(page, uiWait)
	settings.WaitUntil(uiWait, func() bool { return settings.Find("id:settings.search").Focused })
	if app.Exists(dialog) || app.Exists("role:menuitem Settings…") || !app.Exists("id:welcome") {
		t.Fatal("the Welcome window did not return to its page after opening Settings")
	}
	app.Key("mod+,")
	if app.Surface(window).Config().ID != cfg.ID {
		t.Fatal("opening Settings again replaced its window")
	}
	settings.Press(separate)
	if !settings.Close() {
		t.Fatal("the native close button did not dismiss Settings")
	}
	waitSettingsWindowClosed(app)

	app.Press("id:welcome.customize")
	app.Press("id:welcome.allSettings")
	settings = app.Surface(window)
	if !settings.Find(separate).Props.Checked {
		t.Fatal("closing the window applied a staged change")
	}
	settings.Press(separate)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.Press("id:welcome.allSettings")
	app.WaitFor(dialog+" >> "+page, uiWait)
	if len(app.Surfaces()) != 1 || app.Find(dialog+" >> "+separate).Props.Checked {
		t.Fatal("Settings ignored the saved in-window preference")
	}
	app.Key("escape")
	app.WaitForGone(dialog, uiWait)
	app.Find("id:welcome-customize-page")
}

func TestSettingsSynchronizedTheme(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("controls the headless host's system appearance")
	}
	for _, mode := range []struct {
		name, surface string
		separate      bool
	}{
		{"window", "id:settings.window", true},
		{"inline", "index:0", false},
	} {
		t.Run(mode.name, func(t *testing.T) {
			app := startWelcomeFixture(t, func(w *workbench) {
				w.setAppearance(solarizedLight)
				w.setAppearance(followSystem)
				w.storeSetting(w.settingsInSeparateWindow.Set(mode.separate))
			})
			env := core.Environment{Locale: "en", OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: true}
			app.SetEnvironment(env)
			app.Press("id:welcome.customize")
			app.Press("id:welcome.allSettings")
			settings := app.Surface(mode.surface)
			const sync = "id:settings.appearance.sync"
			const picker = "id:settings.appearance.theme"
			assertThemePicker(t, settings.Find(picker), "Islands Dark", true)
			env.Dark = false
			app.SetEnvironment(env)
			assertThemePicker(t, settings.Find(picker), "Islands Light", true)
			settings.Press(sync)
			assertThemePicker(t, settings.Find(picker), "Solarized Light", false)
			settings.Press(picker)
			settings.Press("role:option Islands Dark")
			if mode.separate {
				if got := settings.Find(mode.surface).Style.Background; got != core.RGB(0x191a1c) {
					t.Fatalf("Settings preview fill = %#x, want Islands Dark", got)
				}
			}
			settings.Press("id:settings.cancel")
			if mode.separate {
				waitSettingsWindowClosed(app)
			} else {
				app.WaitForGone("id:settings.dialog", uiWait)
			}
			assertThemePicker(t, app.Find("id:appearance.theme"), "Islands Light", true)

			app.Press("id:welcome.allSettings")
			settings = app.Surface(mode.surface)
			settings.Press(sync)
			settings.Press("id:settings.apply")
			assertThemePicker(t, app.Find("id:appearance.theme"), "Solarized Light", false)
			env.Dark = true
			app.SetEnvironment(env)
			settings.Press(sync)
			assertThemePicker(t, settings.Find(picker), "Islands Dark", true)
			assertThemePicker(t, app.Find("id:appearance.theme"), "Solarized Light", false)
			settings.Press("id:settings.apply")
			assertThemePicker(t, settings.Find(picker), "Islands Dark", true)
			assertThemePicker(t, app.Find("id:appearance.theme"), "Islands Dark", true)
		})
	}
}

func TestPreferredSystemThemes(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("controls the headless host's system appearance")
	}
	app := startWelcomeFixture(t, nil)
	const (
		window       = "id:settings.window"
		sync         = "id:settings.appearance.sync"
		gear         = "id:settings.appearance.preferred"
		popup        = "id:settings.appearance.preferred.popup"
		theme        = "id:settings.appearance.theme"
		welcomeTheme = "id:appearance.theme"
	)
	app.Press("id:welcome.customize")
	open := func() *nsgotest.Surface {
		app.Press("id:welcome.allSettings")
		return app.Surface(window)
	}
	stage := func(settings *nsgotest.Surface) {
		t.Helper()
		if !settings.Find(gear).Props.Disabled {
			t.Fatal("preferred themes available with system synchronization off")
		}
		settings.Press(sync)
		settings.Press(gear)
		settings.WaitFor(popup, uiWait)
		settings.Press("id:settings.appearance.preferred.light")
		settings.Press(`role:option "High Contrast"`)
		settings.Press("id:settings.appearance.preferred.dark")
		settings.Press(`role:option "Solarized Light"`)
		settings.Key("escape")
		settings.WaitForGone(popup, uiWait)
		assertThemePicker(t, settings.Find(theme), "High Contrast", true)
		if got := settings.Find(window).Style.Background; got != core.RGB(0x0e0f11) {
			t.Fatalf("Settings preview fill = %#x, want High Contrast", got)
		}
		assertThemePicker(t, app.Find(welcomeTheme), "Islands Light", false)
	}

	settings := open()
	stage(settings)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = open()
	assertThemePicker(t, settings.Find(theme), "Islands Light", false)
	stage(settings)
	settings.Press("id:settings.apply")
	assertThemePicker(t, app.Find(welcomeTheme), "High Contrast", true)
	if got := app.Find("id:welcome-content").Style.Background; got != core.RGB(0x000000) {
		t.Fatalf("welcome fill = %#x, want High Contrast", got)
	}
	app.SetEnvironment(core.Environment{Locale: "en", OS: core.OSMacOS, Idiom: core.IdiomDesktop, Dark: true})
	assertThemePicker(t, app.Find(welcomeTheme), "Solarized Light", true)
	assertThemePicker(t, settings.Find(theme), "Solarized Light", true)
	if got := app.Find("id:welcome-content").Style.Background; got != core.RGB(0xfdf6e3) {
		t.Fatalf("welcome fill = %#x, want Solarized Light", got)
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Press("id:appearance.sync")
	assertThemePicker(t, app.Find(welcomeTheme), "Islands Light", false)
	app.Press("id:appearance.sync")
	assertThemePicker(t, app.Find(welcomeTheme), "Solarized Light", true)
	settings = open()
	settings.Press(gear)
	assertThemePicker(t, settings.Find("id:settings.appearance.preferred.light"), "High Contrast", false)
	assertThemePicker(t, settings.Find("id:settings.appearance.preferred.dark"), "Solarized Light", false)
}

func TestSettingsEditorColorScheme(t *testing.T) {
	app, _ := viewerFixture(t, map[string][]byte{"draft.txt": {}})
	app.DoublePress("id:folder-entries >> text:draft.txt")
	const editor = "id:document-editor"
	const picker = "id:settings.editorColorScheme.scheme"
	const draft = "id:editor-text >> text:unsaved draft"
	editorID := app.WaitFor(editor, uiWait).ID
	island := app.Find("id:editor-island").Style.Background
	app.Type(editor, "unsaved draft")
	app.WaitFor(draft, uiWait)

	settings := openSettingsSearchResult(t, app, "color scheme", "Color Scheme")
	assertThemePicker(t, settings.Find(picker), "Theme default", false)
	settings.Press(picker)
	settings.Press(`role:option "Solarized Dark"`)
	settings.Press("id:settings.apply")
	if got := app.Find(editor).Style.Background; got != core.RGB(0x002b36) {
		t.Fatalf("editor surface = %#x, want Solarized Dark", got)
	}
	if got := app.Find("id:editor-island").Style.Background; got != island {
		t.Fatalf("editor island fill = %#x, want the interface palette %#x", got, island)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if got := app.Find(editor).ID; got != editorID {
		t.Fatalf("applying the scheme replaced editor %v with %v", editorID, got)
	}
	app.Press(draft)
	app.Key("mod+z")
	app.WaitForGone(draft, uiWait)
	settings = openSettingsSearchResult(t, app, "color scheme", "Color Scheme")
	assertThemePicker(t, settings.Find(picker), "Solarized Dark", false)
	settings.Press(picker)
	settings.Press(`role:option "Theme default"`)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if got := app.Find(editor).Style.Background; got != core.Transparent {
		t.Fatalf("theme default editor fill = %#x, want the inherited surface", got)
	}
}

func TestSettingsCustomAccent(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.customize")
	open := func() *nsgotest.Surface {
		app.Press("id:welcome.allSettings")
		return app.Surface("id:settings.window")
	}
	change := func(settings *nsgotest.Surface) {
		t.Helper()
		settings.Press("id:settings.appearance.accent.custom")
		hex := "id:settings.appearance.accent.picker >> label:Hex color"
		settings.Clear(hex)
		settings.Type(hex, "324d82")
		settings.Key("enter")
		settings.Key("escape")
		settings.WaitForGone("id:settings.appearance.accent.picker", uiWait)
		if got := settings.Find("id:settings.appearance.accent.swatch").Style.Background; got != core.RGB(0x324d82) {
			t.Fatalf("Settings preview accent = %#x, want #324d82", got)
		}
		if !app.Find("id:appearance.accent.blue").Props.Checked {
			t.Fatal("preview changed the workbench accent before Apply")
		}
	}
	settings := open()
	change(settings)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = open()
	if !settings.Find("id:settings.appearance.accent.blue").Props.Checked {
		t.Fatal("cancel saved the custom accent")
	}
	change(settings)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if app.Find("id:appearance.accent.blue").Props.Checked {
		t.Fatal("custom accent did not replace the blue preset")
	}
	settings = open()
	if got := settings.Find("id:settings.appearance.accent.swatch").Style.Background; got != core.RGB(0x324d82) {
		t.Fatalf("saved accent = %#x, want #324d82", got)
	}
}

func TestSettingsSystemProjectPreferences(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("inspects the directory picker's starting directory")
	}
	var w *workbench
	app := startWelcomeFixture(t, func(wb *workbench) { w = wb })
	dir := t.TempDir()
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return nil }
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.Press(`role:treeitem "System Settings"`)
		settings.WaitFor("id:settings.system", uiWait)
		return settings
	}
	stage := func(settings *nsgotest.Surface) {
		settings.Type("id:settings.system.directory", dir)
		settings.Press("id:settings.system.reopen")
		settings.Press("id:settings.system.syncFiles")
	}
	checkPicker := func(want string) {
		t.Helper()
		app.Press("id:project.openFolder")
		if got := app.DirectoryPicks[len(app.DirectoryPicks)-1].Start; got != want {
			t.Fatalf("folder picker starts at %q, want %q", got, want)
		}
	}
	settings := open()
	stage(settings)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	checkPicker("")
	settings = open()
	stage(settings)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	checkPicker(dir)
	app.Post(func() {
		if w.syncOnFocus.Get() {
			t.Error("external file synchronization still enabled after Apply")
		}
	})
	app.Press("id:welcome.customize")
	if app.Find("id:welcome.reopen").Props.Checked {
		t.Fatal("reopen preference did not update in Customize")
	}
	settings = open()
	if got := settings.Find("id:settings.system.directory").Text; got != dir {
		t.Fatalf("reopened default directory = %q, want %q", got, dir)
	}
	if settings.Find("id:settings.system.syncFiles").Props.Checked {
		t.Fatal("reopened file synchronization preference differs")
	}
	settings.Press(`role:button "Collapse System Settings"`)
	settings.WaitForGone(`role:treeitem "HTTP Proxy"`, uiWait)
	settings.Press(`role:button "Expand System Settings"`)
	settings.Press(`role:treeitem "HTTP Proxy"`)
	settings.WaitFor("id:http-proxy.none", uiWait)
}

func TestSettingsFileAutosave(t *testing.T) {
	root := t.TempDir()
	path := filepath.Join(root, "notes.txt")
	const original = "original\n"
	writeSearchFixture(t, root, "notes.txt", original)
	env := core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en", Lifecycle: core.LifecycleActive}
	options := []nsgotest.Option{nsgotest.Size(1120, 760)}
	if nsgotest.Target() == "" {
		options = append(options, nsgotest.Environment(env))
	}
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.SetLocale("en")
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		w := newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, options...)
	app.WaitFor("id:folder-entries >> text:notes.txt", uiWait)
	app.DoublePress("id:folder-entries >> text:notes.txt")
	app.WaitFor("id:document-editor", uiWait)
	const idle = "id:settings.system.saveIdle"
	const seconds = `id:settings.system.idleSeconds >> label:"Idle seconds"`
	const onSwitch = "id:settings.system.saveOnSwitch"
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.Press(`role:treeitem "System Settings"`)
		settings.WaitFor(idle, uiWait)
		return settings
	}
	settings := open()
	if idleOn, switchOn, delay := settings.Find(idle).Props.Checked, settings.Find(onSwitch).Props.Checked, settings.Find(seconds).Text; idleOn || !switchOn || delay != "15" {
		t.Fatalf("autosave defaults = idle %t, switch %t, delay %q", idleOn, switchOn, delay)
	}
	settings.Press(idle)
	settings.Press(onSwitch)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = open()
	if settings.Find(idle).Props.Checked || !settings.Find(onSwitch).Props.Checked {
		t.Fatal("Cancel applied autosave changes")
	}
	settings.Press(idle)
	settings.Press(onSwitch)
	settings.Focus(seconds)
	settings.Clear(seconds)
	settings.Type(seconds, "1")
	settings.Submit(seconds)
	settings.Press("id:settings.apply")
	settings.WaitUntil(uiWait, func() bool { return settings.Find("id:settings.apply").Props.Disabled })
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	diskEquals(t, path, original)
	app.Commit("label:Code editor", "first ")
	app.Advance(750 * time.Millisecond)
	diskEquals(t, path, original)
	app.Commit("label:Code editor", "second ")
	app.Advance(300 * time.Millisecond)
	diskEquals(t, path, original)
	app.Advance(700 * time.Millisecond)
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(path)
		return err == nil && string(data) == "first second original\n"
	})
	settings = open()
	if !settings.Find(idle).Props.Checked || settings.Find(onSwitch).Props.Checked || settings.Find(seconds).Text != "1" {
		t.Fatal("reopened autosave controls differ from the applied settings")
	}
	settings.Press(idle)
	settings.Press(onSwitch)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Commit("label:Code editor", "third ")
	if nsgotest.Target() == "" {
		app.SetEnvironment(env)
		env.Lifecycle = core.LifecycleInactive
		app.SetEnvironment(env)
	} else {
		app.Key("alt+f12")
		app.WaitFor("id:terminal-session", uiWait)
	}
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(path)
		return err == nil && string(data) == "first second third original\n"
	})
}

func TestSettingsDateFormatsApplyToGitLog(t *testing.T) {
	root := t.TempDir()
	initGitFixture(t, root)
	writeSearchFixture(t, root, "notes.txt", "record\n")
	execGit(t, root, "add", "notes.txt")
	execGit(t, root, "commit", "-qm", "Log timestamp", "--date=2025-10-11T12:00:00Z")
	app := startLocalProject(t, root)
	app.Resize(1360, 760)
	app.WaitFor("id:git.head", uiWait)
	app.ChooseMenu("Git", "Show Git Log")
	const date = `role:option "Log timestamp" >> id:git-log.date`
	app.WaitFor(date, uiWait)
	before := app.Find(date).Text
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.Type("id:settings.search", "Date Formats")
		settings.Press(`role:treeitem "Date Formats"`)
		settings.WaitFor("id:settings.date.formats.preview", uiWait)
		return settings
	}
	const pattern = "id:settings.date.formats.pattern"
	stage := func(settings *nsgotest.Surface) {
		t.Helper()
		if !settings.Find(pattern).Props.Disabled || !settings.Find("id:settings.date.formats.24Hour").Props.Disabled {
			t.Fatal("format fields were enabled with the override off")
		}
		settings.Press("id:settings.date.formats.override")
		settings.Clear(pattern)
		settings.Type(pattern, "yyyy_MM_dd")
		settings.Press("id:settings.date.formats.pretty")
		settings.Press("id:settings.date.formats.24Hour")
		preview := settings.Find("id:settings.date.formats.preview").Text
		if !strings.Contains(preview, "_") || !strings.Contains(preview, "M") {
			t.Fatalf("preview did not use the custom pattern and 12-hour time: %q", preview)
		}
	}
	settings := open()
	stage(settings)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := app.Find(date).Text; got != before {
		t.Fatalf("Cancel changed the Git log from %q to %q", before, got)
	}
	settings = open()
	stage(settings)
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool { return strings.HasPrefix(app.Find(date).Text, "2025_10_11 ") })
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = open()
	if settings.Find(pattern).Text != "yyyy_MM_dd" || settings.Find("id:settings.date.formats.24Hour").Props.Checked {
		t.Fatal("reopened Date Formats differs from the Git Log preference")
	}
}

func TestSettingsLanguageAndNavigation(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.customize")
	app.Press("id:welcome.allSettings")
	settings := app.Surface("id:settings.window")
	settings.Press(`role:button "Expand System Settings"`)
	settings.Press(`role:treeitem "Language and Region"`)
	const picker = "id:settings.language.select"
	settings.WaitFor(picker, uiWait)
	settings.Press("id:settings.back")
	settings.WaitFor("id:settings.appearance", uiWait)
	settings.Press("id:settings.forward")
	settings.WaitFor(picker, uiWait)
	change := func() {
		settings.Press(picker)
		settings.Press(`role:option "简体中文 (Chinese, Simplified)"`)
		settings.Find("id:settings.apply >> text:Apply")
		app.Find("id:welcome.customize >> text:Customize")
	}
	change()
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Press("id:welcome.allSettings")
	settings = app.Surface("id:settings.window")
	settings.Find(picker + " >> text:English")
	change()
	settings.Press("id:settings.apply")
	settings.WaitFor("id:settings.apply >> text:应用", uiWait)
	app.WaitFor("id:welcome.customize >> text:自定义", uiWait)
	settings.Find(picker + " >> text:简体中文 (Chinese, Simplified)")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:welcome.allSettings")
	settings = app.Surface("id:settings.window")
	settings.WaitFor(`role:treeitem "语言和地区"`, uiWait)
	settings.Find(picker + " >> text:简体中文 (Chinese, Simplified)")
}

func TestSettingsProjectOpeningPolicy(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("substitutes the directory picker's project path")
	}
	parent := t.TempDir()
	first, second := filepath.Join(parent, "first"), filepath.Join(parent, "second")
	writeSearchFixture(t, first, "first.txt", "first\n")
	writeSearchFixture(t, second, "second.txt", "second\n")
	app := startLocalProject(t, first)
	app.WaitFor("id:folder-entries >> text:first.txt", uiWait)
	app.PickDirectories = func(nsgotest.DirectoryPick) []core.Directory { return []core.Directory{{Path: second}} }
	app.Key("mod+o")
	app.WaitFor("id:project.open.prompt", uiWait)
	app.Key("escape")
	app.WaitForGone("id:project.open.prompt", uiWait)
	app.Find("id:folder-entries >> text:first.txt")
	change := func(policy string) {
		app.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.Press(`role:treeitem "System Settings"`)
		settings.Press("id:settings.system.openIn." + policy)
		settings.Press("id:settings.ok")
		waitSettingsWindowClosed(app)
	}
	change("new")
	app.Key("mod+o")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	secondWindow := app.Surface("index:1")
	secondWindow.WaitFor("id:project-trust.accept", uiWait)
	secondWindow.Press("id:project-trust.accept")
	secondWindow.WaitFor("id:folder-entries >> text:second.txt", uiWait)
	app.Find("id:folder-entries >> text:first.txt")
	if !secondWindow.Close() {
		t.Fatal("closing the second project did not close its window")
	}
	change("same")
	app.Key("mod+o")
	app.WaitFor("id:folder-entries >> text:second.txt", uiWait)
	app.WaitForGone("id:folder-entries >> text:first.txt", uiWait)
}

func TestSettingsExitAndClosedTabs(t *testing.T) {
	if nsgotest.Target() != "" {
		t.Skip("examines simulated close and quit requests")
	}
	root := t.TempDir()
	writeSearchFixture(t, root, "note.txt", "example\n")
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:note.txt")
	app.WaitFor("id:document-editor", uiWait)
	app.RequestQuit(false)
	app.WaitFor("id:exit.confirmation", uiWait)
	app.Press("id:exit.cancel")
	app.WaitForGone("id:exit.confirmation", uiWait)
	app.Find("id:document-editor")
	app.Key("mod+,")
	settings := app.Surface("id:settings.window")
	settings.Press(`role:treeitem "System Settings"`)
	settings.Press("id:settings.system.closeTabs")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	app.Submit("id:recent.search")
	app.WaitFor("id:folder-entries >> text:note.txt", uiWait)
	if app.Exists("id:document-editor") {
		t.Fatal("closing the project retained its editor tabs")
	}
	app.Key("mod+,")
	settings = app.Surface("id:settings.window")
	settings.Press("id:settings.system.closeWithoutWelcome")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("File", "Close Project")
	if len(app.Surfaces()) != 0 {
		t.Fatal("Close Project kept the window open")
	}
}

func TestSettingsWorkbenchChrome(t *testing.T) {
	app, root := viewerFixture(t, map[string][]byte{"draft.txt": []byte("draft\n")})
	app.DoublePress("id:folder-entries >> text:draft.txt")
	const editor = "id:document-editor"
	editorID := app.WaitFor(editor, uiWait).ID
	const (
		prefix  = "id:settings.appearance."
		toolbar = "id:appearance.menu"
		status  = "id:status-bar"
		stripe  = "id:project-stripe"
	)
	settings := openSettingsSearchResult(t, app, "custom font", "Appearance")
	settings.Press(prefix + "toolWindowBackground")
	settings.Press(prefix + "mainToolbar")
	settings.Press(prefix + "statusBar")
	settings.Press(prefix + "navigationBar")
	settings.Press(`role:option "Top"`)
	settings.Press(prefix + "fullPathInTitle")
	settings.Press(prefix + "projectColors")
	settings.Press(prefix + "toolWindowBars")
	settings.Press(prefix + "toolNames")
	app.Find(toolbar)
	app.Find(status)
	app.Find(stripe)
	settings.Press("id:settings.apply")
	app.WaitForGone(toolbar, uiWait)
	app.WaitForGone(status, uiWait)
	app.WaitForGone(stripe, uiWait)
	crumbs := app.Find("id:breadcrumbs").Bounds()
	if crumbs.Origin.Y >= app.Find(editor).Bounds().Origin.Y {
		t.Fatalf("top navigation bar placed below the editor: %v", crumbs)
	}
	title := filepath.Base(root) + " – " + filepath.Join(root, "draft.txt")
	if got := app.Find("id:project-window-title").Text; got != title {
		t.Fatalf("compact title = %q, want %q", got, title)
	}
	if got := app.Find("id:project-pane").Style.Background; got != core.RGB(0xf7f8f9) {
		t.Fatalf("Project pane = %#x, want Islands Light raised surface", got)
	}
	settings.Press(prefix + "mainToolbar")
	settings.Press(prefix + "toolWindowBars")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Find(toolbar)
	app.Find(stripe)
	app.WaitForGone("id:project-frame-tint", uiWait)
	app.Find("id:project.toggle >> text:Project")
	if app.Find(editor).ID != editorID {
		t.Fatal("changing appearance replaced the mounted editor")
	}
}

func TestSettingsIDEZoom(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.customize")
	app.Press("id:welcome.allSettings")
	settings := app.Surface("id:settings.window")
	const picker = "id:settings.appearance.zoom"
	const workbench = "id:workbench"
	before := app.Find(workbench).Frame.Size
	assertThemePicker(t, settings.Find(picker), "100%", false)
	settings.Press(picker)
	settings.Press("role:option 125%")
	if app.Find(workbench).Frame.Size != before {
		t.Fatal("zoom applied before confirmation")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Press("id:welcome.allSettings")
	settings = app.Surface("id:settings.window")
	assertThemePicker(t, settings.Find(picker), "100%", false)
	settings.Press(picker)
	settings.Press("role:option 125%")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitUntil(uiWait, func() bool { return app.Find(workbench).Style.Transform.ScaleX == 1.25 })
	if got := app.Find(workbench).Frame.Size.Width; got != before.Width/1.25 {
		t.Fatalf("zoomed layout width = %v", got)
	}
	app.Key("ctrl+alt+0")
	app.WaitUntil(uiWait, func() bool { return app.Find(workbench).Frame.Size == before })
	app.Press("id:welcome.appearance")
	app.Press("role:menuitem Settings…")
	settings = app.Surface("id:settings.window")
	assertThemePicker(t, settings.Find(picker), "100%", false)
}

func TestSettingsReassignShortcut(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.customize")
	app.Press("id:welcome.configureKeymap")
	settings := app.Surface("id:settings.window")
	const search = "id:settings.keymap.search"
	const view = "id:workbench"
	const action = `id:settings.keymap.actions >> role:treeitem "Zoom IDE In"`
	const record = "id:settings.keymap.record"
	const key = "ctrl+shift+f9"
	stage := func() {
		t.Helper()
		settings.Type(search, "Zoom IDE In")
		settings.Press(action)
		settings.Press("id:settings.keymap.add")
		settings.WaitFor(record, uiWait)
		settings.Focus("id:settings.keymap.stroke")
		settings.Key("ctrl+alt+0")
		settings.WaitFor("id:settings.keymap.conflict >> text:Reset IDE Zoom", uiWait)
		if settings.Find("id:settings.keymap.assign").Props.Disabled {
			t.Fatal("a conflict should open the assignment confirmation")
		}
		settings.Key(key)
		settings.Press("id:settings.keymap.assign")
		settings.WaitForGone(record, uiWait)
	}
	stage()
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	before := app.Find(view).Frame.Size
	app.Key(key)
	if got := app.Find(view).Frame.Size; got != before {
		t.Fatal("Cancel changed the active shortcut")
	}
	app.Press("id:welcome.configureKeymap")
	settings = app.Surface("id:settings.window")
	stage()
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("ctrl+alt+=")
	app.WaitUntil(uiWait, func() bool { return app.Find(view).Style.Transform.ScaleX == 1.1 })
	app.Key("ctrl+alt+0")
	app.WaitUntil(uiWait, func() bool { return app.Find(view).Frame.Size == before })
	app.Key(key)
	app.WaitUntil(uiWait, func() bool { return app.Find(view).Style.Transform.ScaleX == 1.1 })
	app.Key("ctrl+alt+0")
	app.WaitUntil(uiWait, func() bool { return app.Find(view).Frame.Size == before })
}

func TestSettingsKeymapProfiles(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.customize")
	app.Press("id:welcome.configureKeymap")
	settings := app.Surface("id:settings.window")
	profile := "id:settings.keymap.profile"
	settings.Press(profile)
	settings.Press(`role:option "VS Code (macOS)"`)
	settings.WaitFor(`id:settings.keymap.profile >> text:"VS Code (macOS)"`, uiWait)

	settings.Clear("id:settings.keymap.search")
	settings.Type("id:settings.keymap.search", "Find in Files")
	action := `id:settings.keymap.actions >> role:treeitem "Find in Files…"`
	settings.WaitFor(action, uiWait)
	if got := settingsKeymapShortcuts(settings); got != "⇧ ⌘ F" {
		t.Fatalf("VS Code Find in Files shortcut = %q, want ⇧ ⌘ F", got)
	}
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	app.Press("id:welcome.customize")
	app.Press("id:welcome.configureKeymap")
	settings = app.Surface("id:settings.window")
	profile = "id:settings.keymap.profile"
	settings.WaitFor(`id:settings.keymap.profile >> text:"VS Code (macOS)"`, uiWait)
	settings.Press(profile)
	settings.Press(`role:option "Eclipse (macOS)"`)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Keymap")
	settings.WaitFor(`id:settings.keymap.profile >> text:"Eclipse (macOS)"`, uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
}

func TestSettingsManageCustomKeymap(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	open := func() *nsgotest.Surface {
		t.Helper()
		app.Press("id:welcome.customize")
		app.Press("id:welcome.configureKeymap")
		return app.Surface("id:settings.window")
	}
	duplicate := func(settings *nsgotest.Surface, label string) {
		t.Helper()
		settings.Press("id:settings.keymap.schemeMenu")
		settings.Press(`role:menuitem "Duplicate…"`)
		settings.WaitFor("id:settings.keymap.nameDialog", uiWait)
		settings.Clear("id:settings.keymap.name")
		settings.Type("id:settings.keymap.name", label)
		settings.Press("id:settings.keymap.nameSave")
	}

	settings := open()
	duplicate(settings, "Discarded")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = open()
	settings.WaitFor(`id:settings.keymap.profile >> text:"macOS"`, uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	duplicate(settings, "Work")
	settings.WaitFor(`id:settings.keymap.profile >> text:"Work"`, uiWait)
	settings.Type("id:settings.keymap.search", "Zoom IDE In")
	const zoomAction = `id:settings.keymap.actions >> role:treeitem "Zoom IDE In"`
	const customShortcut = "ctrl+shift+alt+q"
	settings.WaitFor(zoomAction, uiWait)
	settings.Press(zoomAction)
	settings.Press("id:settings.keymap.add")
	settings.Focus("id:settings.keymap.stroke")
	settings.Key(customShortcut)
	settings.Press("id:settings.keymap.assign")
	settings.WaitUntil(uiWait, func() bool { return strings.Contains(settingsKeymapShortcuts(settings), "Q") })
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitFor(`id:settings.keymap.profile >> text:"Work"`, uiWait)
	settings.Clear("id:settings.keymap.search")
	settings.Type("id:settings.keymap.search", "Zoom IDE In")
	settings.WaitUntil(uiWait, func() bool { return strings.Contains(settingsKeymapShortcuts(settings), "Q") })
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	const workbench = "id:workbench"
	initialSize := app.Find(workbench).Frame.Size
	app.Key(customShortcut)
	app.WaitUntil(uiWait, func() bool { return app.Find(workbench).Style.Transform.ScaleX == 1.1 })
	app.Key("ctrl+alt+0")
	app.WaitUntil(uiWait, func() bool { return app.Find(workbench).Frame.Size == initialSize })

	settings = open()
	settings.WaitFor(`id:settings.keymap.profile >> text:"Work"`, uiWait)
	settings.Press("id:settings.keymap.schemeMenu")
	settings.Press(`role:menuitem "Rename…"`)
	settings.WaitFor("id:settings.keymap.nameDialog", uiWait)
	settings.Clear("id:settings.keymap.name")
	settings.Type("id:settings.keymap.name", "Personal")
	settings.Press("id:settings.keymap.nameSave")
	settings.WaitFor(`id:settings.keymap.profile >> text:"Personal"`, uiWait)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitFor(`id:settings.keymap.profile >> text:"Personal"`, uiWait)
	settings.Press("id:settings.keymap.schemeMenu")
	settings.Press(`role:menuitem "Delete"`)
	settings.WaitFor("id:settings.keymap.deleteDialog", uiWait)
	settings.Press("id:settings.keymap.deleteConfirm")
	settings.WaitFor(`id:settings.keymap.profile >> text:"macOS"`, uiWait)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = open()
	settings.WaitFor(`id:settings.keymap.profile >> text:"macOS"`, uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	before := app.Find(workbench).Frame.Size
	app.Key(customShortcut)
	if got := app.Find(workbench).Frame.Size; got != before {
		t.Fatal("deleted custom keymap's shortcut remained active")
	}
}

func TestSettingsReformatOnSave(t *testing.T) {
	root := t.TempDir()
	const initial = "package fixture\n"
	writeSearchFixture(t, root, "sample.go", initial)
	app := startLocalProject(t, root)
	app.DoublePress("id:folder-entries >> text:sample.go")
	app.WaitFor("id:document-editor >> text:package fixture", uiWait)
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.Type("id:settings.search", "Actions on Save")
		settings.Press(`role:treeitem "Actions on Save"`)
		return settings
	}
	const format = "id:settings.saveActions.reformat"
	settings := open()
	settings.Press(format)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = open()
	if settings.Find(format).Props.Checked {
		t.Fatal("Cancel enabled formatting on save")
	}
	settings.Press(format)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("mod+l")
	const coordinates = "id:goto-line.coordinates"
	app.WaitFor(coordinates, uiWait)
	app.Clear(coordinates)
	app.Type(coordinates, "2:1")
	app.Submit(coordinates)
	app.WaitForGone(coordinates, uiWait)
	app.Commit("label:Code editor", "\nfunc note(){println(1)}\n")
	app.Key("mod+s")
	path := filepath.Join(root, "sample.go")
	const formatted = "package fixture\n\nfunc note() { println(1) }\n"
	app.WaitUntil(uiWait, func() bool {
		data, err := os.ReadFile(path)
		return err == nil && string(data) == formatted
	})
	app.WaitFor("id:document-editor >> text:func note() { println(1) }", uiWait)
	app.WaitForGone("id:document-dirty", uiWait)
	app.Key("mod+z")
	app.WaitFor("id:document-editor >> text:func note(){println(1)}", uiWait)
	diskEquals(t, path, formatted)
}

func TestSettingsInterfaceFont(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.customize")
	const (
		label    = "id:welcome.customize >> text:Customize"
		toggle   = "id:settings.appearance.customFont"
		family   = "id:settings.appearance.fontFamily"
		fallback = "id:settings.appearance.fontFallback"
		size     = "id:settings.appearance.fontSize"
	)
	open := func() *nsgotest.Surface {
		app.Press("id:welcome.allSettings")
		return app.Surface("id:settings.window")
	}
	stage := func(settings *nsgotest.Surface) {
		t.Helper()
		if !settings.Find(family).Props.Disabled || !settings.Find(fallback).Props.Disabled {
			t.Fatal("custom font fields are enabled by default")
		}
		settings.Press(toggle)
		settings.Type(family, "Arial")
		settings.Type(fallback, "PingFang SC")
		replaceNumberSetting(settings, size, 16)
	}
	defaultFont := app.Find(label).TextStyle.Font
	settings := open()
	stage(settings)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	if got := app.Find(label).TextStyle.Font; !got.Equal(defaultFont) {
		t.Fatalf("Cancel changed the interface font to %v", got)
	}
	settings = open()
	stage(settings)
	settings.Press("id:settings.apply")
	if got := app.Find(label).TextStyle.Font; got.Family != "Arial, PingFang SC" || got.Size != 16 {
		t.Fatalf("interface font = %v, want Arial with PingFang SC at 16 pt", got)
	}
	settings.Press(toggle)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	if got := app.Find(label).TextStyle.Font; !got.Equal(defaultFont) {
		t.Fatalf("disabled custom font = %v, want %v", got, defaultFont)
	}
	settings = open()
	if got := settings.Find(family).Text; got != "Arial" {
		t.Fatalf("stored custom family = %q, want Arial", got)
	}
}

func TestSettingsInterfaceFontPicker(t *testing.T) {
	app := startWelcomeFixture(t, nil)
	app.Press("id:welcome.customize")
	app.Press("id:welcome.allSettings")
	settings := app.Surface("id:settings.window")
	const (
		toggle   = "id:settings.appearance.customFont"
		family   = "id:settings.appearance.fontFamily"
		fallback = "id:settings.appearance.fontFallback"
	)
	settings.Press(toggle)
	settings.Focus(family)
	settings.WaitFor(family+".options >> role:option Inter", uiWait)
	settings.Press(family + ".options >> role:option Inter")
	settings.WaitForGone(family+".options", uiWait)
	if !settings.Find(family).Focused || settings.Find(family).Text != "Inter" {
		t.Fatal("selecting an interface font did not update the field and restore focus")
	}
	settings.Focus(fallback)
	settings.WaitFor(fallback+".options >> role:option JetBrains Mono", uiWait)
	settings.Press(fallback + ".options >> role:option JetBrains Mono")
	settings.WaitForGone(fallback+".options", uiWait)
	if !settings.Find(fallback).Focused || settings.Find(fallback).Text != "JetBrains Mono" {
		t.Fatal("selecting a fallback font did not update the field and restore focus")
	}
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		return app.Find("id:welcome.customize >> text:Customize").TextStyle.Font.Family == "Inter, JetBrains Mono"
	})
}

func TestSettingsProjectBackground(t *testing.T) {
	app, _ := viewerFixture(t, map[string][]byte{"draft.txt": []byte("draft\n")})
	image := filepath.Join(t.TempDir(), "background.png")
	if err := os.WriteFile(image, viewerPNG(t, 24, 16), 0600); err != nil {
		t.Fatal(err)
	}
	const (
		prefix = "id:settings.appearance.background."
		canvas = "id:project-background"
	)
	settings := openSettingsSearchResult(t, app, "custom font", "Appearance")
	if !settings.Find(prefix+"fill").Props.Disabled || !settings.Find(prefix+"anchor").Props.Disabled {
		t.Fatal("background controls enabled with no image")
	}
	settings.Type(prefix+"path", image)
	settings.WaitFor(prefix+"preview", uiWait)
	settings.Press(prefix + "fill")
	settings.Press(`role:option "Tile"`)
	settings.Press(prefix + "anchor")
	settings.Press(`role:option "Bottom right"`)
	replaceNumberSetting(settings, prefix+"opacity", 30)
	if app.Exists(canvas) {
		t.Fatal("draft image changed the workbench before Apply")
	}
	settings.Press("id:settings.apply")
	imageView := app.WaitFor(canvas, uiWait)
	if opacity := imageView.Style.Opacity; opacity != .30 {
		t.Fatalf("workbench image opacity = %v, want .30", opacity)
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.DoublePress("id:folder-entries >> text:draft.txt")
	app.WaitFor("id:document-editor", uiWait)
	settings = openSettingsSearchResult(t, app, "custom font", "Appearance")
	assertThemePicker(t, settings.Find(prefix+"fill"), "Tile", false)
	assertThemePicker(t, settings.Find(prefix+"anchor"), "Bottom right", false)
	settings.Clear(prefix + "path")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.WaitForGone(canvas, uiWait)
}
