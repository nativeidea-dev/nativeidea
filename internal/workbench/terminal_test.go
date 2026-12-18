package workbench

import (
	"encoding/json"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestTerminalPreferencesUnmarshalDefaults(t *testing.T) {
	var preferences terminalPreferences
	if err := json.Unmarshal([]byte(`{"ShellPath":"/bin/zsh"}`), &preferences); err != nil {
		t.Fatal(err)
	}
	if preferences.ShellPath != "/bin/zsh" || !preferences.UseEditorFont || !preferences.CloseOnExit ||
		!preferences.MouseReporting || !preferences.AudibleBell || !preferences.OverrideIDEShortcuts ||
		!preferences.PasteOnMiddle || !preferences.CursorBlink || preferences.NoLinkHighlight || preferences.OptionAsMeta ||
		preferences.Columns != 0 || preferences.Rows != 0 {
		t.Fatalf("legacy terminal preferences lost defaults: %+v", preferences)
	}
	var disabled terminalPreferences
	if err := json.Unmarshal([]byte(`{"AudibleBell":false,"OverrideIDEShortcuts":false}`), &disabled); err != nil {
		t.Fatal(err)
	}
	if disabled.AudibleBell || disabled.OverrideIDEShortcuts {
		t.Fatalf("explicit false terminal preferences were overwritten: %+v", disabled)
	}
}

func TestTerminalProjectPTY(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("the fixture uses a POSIX shell")
	}
	t.Setenv("SHELL", "/bin/sh")
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	var current atomic.Pointer[terminal.Terminal]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		cx.Effect(func() {
			if tree := w.project.Get(); tree != nil {
				if tab := tree.terminals.active.Get(); tab != nil {
					if term := tab.terminal.Get(); term != nil {
						current.Store(term)
					}
				}
			}
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries", uiWait)
	app.Key("alt+f12")
	app.WaitFor("id:terminal-session-screen", uiWait)
	app.WaitUntil(uiWait, func() bool { return current.Load() != nil })
	first := current.Load()
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("test terminal: %q", first.Text())
		}
	})

	for _, key := range []string{"p", "w", "d", "enter"} {
		app.Key(key)
	}
	app.WaitUntil(uiWait, func() bool { return strings.Contains(first.Text(), "\n"+root+"\n") })
	width, _ := first.Size()
	app.Resize(720, 540)
	app.WaitUntil(uiWait, func() bool {
		cols, _ := first.Size()
		return cols > 0 && cols < width
	})

	first.Paste("printf '\\nPTYWAIT\\n'; sleep 30")
	first.Send([]byte("\r"))
	app.WaitUntil(uiWait, func() bool { return strings.Contains(first.Text(), "\nPTYWAIT") })
	app.Key("ctrl+c")
	first.Paste("printf '\\nPTYRESUMED\\n'")
	first.Send([]byte("\r"))
	app.WaitUntil(uiWait, func() bool { return strings.Contains(first.Text(), "\nPTYRESUMED\n") })

	app.Press("id:terminal.new")
	app.WaitUntil(uiWait, func() bool { return current.Load() != first })
	second := current.Load()
	second.Paste("exit 7")
	second.Send([]byte("\r"))
	app.WaitUntil(uiWait, func() bool {
		select {
		case <-second.Done():
			return true
		default:
			return false
		}
	})
	if second.ExitCode() != 7 {
		t.Fatalf("exit code = %d", second.ExitCode())
	}
	first.Paste("sleep 30")
	first.Send([]byte("\r"))
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	select {
	case <-first.Done():
	case <-time.After(uiWait):
		t.Fatal("closing the project left the PTY running")
	}
}

func TestSettingsTerminalPreferences(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses a POSIX terminal fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	root := t.TempDir()
	writeSearchFixture(t, root, "tools/sub/fixture.txt", "terminal\n")
	var current atomic.Pointer[terminal.Terminal]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		cx.Effect(func() {
			if tree := w.project.Get(); tree != nil {
				if tab := tree.terminals.active.Get(); tab != nil {
					current.Store(tab.terminal.Get())
					return
				}
			}
			current.Store(nil)
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries", uiWait)
	open := func() *nsgotest.Surface {
		app.Key("mod+,")
		settings := app.Surface("id:settings.window")
		settings.Type("id:settings.search", "Terminal")
		settings.Press("role:treeitem Terminal")
		return settings
	}
	const prefix = "id:settings.terminal."
	settings := open()
	if !settings.Find(prefix+"audibleBell").Props.Checked || !settings.Find(prefix+"overrideIDEShortcuts").Props.Checked {
		t.Fatal("new terminal shortcut and bell preferences are not enabled by default")
	}
	settings.Type(prefix+"directory", "tools/sub")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = open()
	if settings.Find(prefix+"directory").Text != "" {
		t.Fatal("Cancel applied a terminal directory")
	}
	settings.Type(prefix+"directory", "tools/sub")
	settings.Type(prefix+"environment", "NATIVEIDEA_TERMINAL_FIXTURE=active")
	settings.Type(prefix+"tabName", "Tool Shell")
	settings.Type(prefix+"shell", "/bin/sh")
	settings.Press(prefix + "audibleBell")
	settings.Press(prefix + "overrideIDEShortcuts")
	settings.Press(prefix + "closeOnExit")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Key("alt+f12")
	app.WaitFor("id:terminal-session-screen", uiWait)
	app.Find("role:tab Tool Shell")
	app.WaitUntil(uiWait, func() bool { return current.Load() != nil })
	term := current.Load()
	term.Paste("printf '\\n%s:%s\\n' \"$NATIVEIDEA_TERMINAL_FIXTURE\" \"${PWD##*/}\"")
	term.Send([]byte("\r"))
	app.WaitUntil(uiWait, func() bool { return strings.Contains(term.Text(), "\nactive:sub\n") })
	term.Paste("exit 0")
	term.Send([]byte("\r"))
	app.WaitUntil(uiWait, func() bool {
		select {
		case <-term.Done():
			return true
		default:
			return false
		}
	})
	app.Find("role:tab Tool Shell")
	settings = open()
	if settings.Find(prefix + "closeOnExit").Props.Checked {
		t.Fatal("reopened close-on-exit differs from the applied setting")
	}
	if settings.Find(prefix+"audibleBell").Props.Checked || settings.Find(prefix+"overrideIDEShortcuts").Props.Checked {
		t.Fatal("reopened terminal preferences lost their disabled values")
	}
	settings.Press(prefix + "audibleBell")
	settings.Press(prefix + "overrideIDEShortcuts")
	settings.Press(prefix + "closeOnExit")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	app.Press("id:terminal.new")
	app.WaitUntil(uiWait, func() bool { return current.Load() != nil && current.Load() != term })
	current.Load().Paste("exit")
	current.Load().Send([]byte("\r"))
	app.WaitForGone("role:tab Tool Shell (2)", uiWait)
	app.Find("role:tab Tool Shell")
}

func TestTerminalCommandMarkNavigation(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses a POSIX terminal fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	root := t.TempDir()
	var w *workbench
	var current atomic.Pointer[terminal.Terminal]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.Columns, p.Rows = 40, 6
			return p
		})
		cx.Effect(func() {
			if tree := w.project.Get(); tree != nil {
				if tab := tree.terminals.active.Get(); tab != nil {
					current.Store(tab.terminal.Get())
					return
				}
			}
			current.Store(nil)
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries", uiWait)
	app.Key("alt+f12")
	app.WaitFor("id:terminal-session-screen", uiWait)
	app.WaitUntil(uiWait, func() bool { return current.Load() != nil })
	term := current.Load()
	for index := range 3 {
		term.Feed([]byte(
			"\x1b]133;A\a$ \x1b]133;B\acmd" + string(rune('1'+index)) + "\r\n" +
				strings.Repeat("output\r\n", 8) + "\x1b]133;C\a\x1b]133;D;0\a",
		))
	}
	term.Feed([]byte("\x1b]133;A\a$ \x1b]133;B\a"))
	app.WaitFor("id:terminal.command.previous", uiWait)
	app.WaitFor("id:terminal.command.next", uiWait)
	if marks := term.CommandMarks(); len(marks) != 4 {
		t.Fatalf("terminal marks = %d, want 4", len(marks))
	}
	const menu = "id:" + popupMenuID
	app.RightClick("id:terminal-session-screen")
	app.WaitFor(menu+` >> label:"Previous Command"`, uiWait)
	app.WaitFor(menu+` >> label:"Next Command"`, uiWait)
	app.Key("Escape")
	app.Press("id:terminal.command.previous")
	app.Settle()
	previousOne := term.PreviousCommandMark()
	previousTwo := term.PreviousCommandMark()
	previousThree := term.PreviousCommandMark()
	if !previousOne || !previousTwo || previousThree {
		t.Fatalf("Previous Command toolbar action movement = %v, %v, %v", previousOne, previousTwo, previousThree)
	}
	app.Press("id:terminal.command.next")
	app.Settle()
	nextOne := term.NextCommandMark()
	nextTwo := term.NextCommandMark()
	nextThree := term.NextCommandMark()
	if !nextOne || !nextTwo || nextThree {
		t.Fatalf("Next Command toolbar action movement = %v, %v, %v", nextOne, nextTwo, nextThree)
	}
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
}

func TestTerminalSizeAndInteractionSettings(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses a POSIX terminal fixture")
	}
	t.Setenv("SHELL", "/bin/sh")
	root := t.TempDir()
	var w *workbench
	var current atomic.Pointer[terminal.Terminal]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		cx.Effect(func() {
			if tree := w.project.Get(); tree != nil {
				if tab := tree.terminals.active.Get(); tab != nil {
					current.Store(tab.terminal.Get())
					return
				}
			}
			current.Store(nil)
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries", uiWait)
	settings := openSettingsPage(t, app, "Terminal")
	const prefix = "id:settings.terminal."
	if !settings.Find(prefix+"linkHighlight").Props.Checked || settings.Find(prefix+"optionAsMeta").Props.Checked {
		t.Fatal("terminal link and Option-as-Meta defaults are incorrect")
	}
	if nsgotest.Target() == "macos" {
		settings.Screenshot("terminal-settings-top")
		settings.ScrollIntoView(prefix + "optionAsMeta")
		settings.Screenshot("terminal-settings-controls")
	}
	replaceNumberSetting(settings, prefix+"columns", 72)
	replaceNumberSetting(settings, prefix+"rows", 18)
	settings.Press(prefix + "linkHighlight")
	settings.Press(prefix + "optionAsMeta")
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Key("alt+f12")
	app.WaitFor("id:terminal-session-screen", uiWait)
	app.WaitUntil(uiWait, func() bool {
		term := current.Load()
		if term == nil {
			return false
		}
		columns, rows := term.Size()
		return columns == 72 && rows == 18
	})

	settings = openSettingsPage(t, app, "Terminal")
	replaceNumberSetting(settings, prefix+"columns", 64)
	replaceNumberSetting(settings, prefix+"rows", 14)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	term := current.Load()
	app.WaitUntil(uiWait, func() bool {
		columns, rows := term.Size()
		return columns == 72 && rows == 18
	})
	settings = openSettingsPage(t, app, "Terminal")
	replaceNumberSetting(settings, prefix+"columns", 64)
	replaceNumberSetting(settings, prefix+"rows", 14)
	settings.Press("id:settings.apply")
	app.WaitUntil(uiWait, func() bool {
		columns, rows := term.Size()
		return columns == 64 && rows == 14
	})
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	settings = openSettingsPage(t, app, "Terminal")
	if settings.Find(prefix+"linkHighlight").Props.Checked || !settings.Find(prefix+"optionAsMeta").Props.Checked {
		t.Fatal("applied terminal interaction settings were not retained")
	}
	columns := settings.Find(prefix + "columns >> role:spinbutton").Text
	rows := settings.Find(prefix + "rows >> role:spinbutton").Text
	if columns != "64" || rows != "14" {
		t.Fatalf("terminal dimensions did not reopen at 64x14: columns=%q rows=%q", columns, rows)
	}
	replaceNumberSetting(settings, prefix+"columns", 40)
	replaceNumberSetting(settings, prefix+"rows", 10)
	settings.Press("id:settings.reset")
	if settings.Find(prefix+"linkHighlight").Props.Checked || !settings.Find(prefix+"optionAsMeta").Props.Checked {
		t.Fatal("Reset did not restore the last applied terminal interaction settings")
	}
	if settings.Find(prefix+"columns >> role:spinbutton").Text != "64" || settings.Find(prefix+"rows >> role:spinbutton").Text != "14" {
		t.Fatal("Reset did not restore the last applied terminal dimensions")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	settings = openSettingsPage(t, app, "Terminal")
	if settings.Find(prefix+"columns >> role:spinbutton").Text != "64" || settings.Find(prefix+"rows >> role:spinbutton").Text != "14" {
		t.Fatal("Cancel after Reset changed the applied terminal dimensions")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	var got terminalPreferences
	app.Post(func() { got = w.terminalPreferences.Get() })
	app.Settle()
	if got.Columns != 64 || got.Rows != 14 || !got.NoLinkHighlight || !got.OptionAsMeta {
		t.Fatalf("effective terminal settings = %+v", got)
	}
}

func TestSettingsTerminalCommandNotifications(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses the POSIX terminal integration")
	}
	shell, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("requires Zsh")
	}
	root, startup := t.TempDir(), t.TempDir()
	writeSearchFixture(t, startup, ".zshrc", "PROMPT='fixture-shell> '\n")
	var current atomic.Pointer[terminal.Terminal]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		cx.Effect(func() {
			if tree := w.project.Get(); tree != nil {
				if tab := tree.terminals.active.Get(); tab != nil {
					current.Store(tab.terminal.Get())
				}
			}
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1120, 760))
	app.WaitFor("id:folder-entries", uiWait)
	settings := openSettingsPage(t, app, "Terminal")
	settings.Type("id:settings.terminal.shell", shell)
	settings.Type("id:settings.terminal.environment", "ZDOTDIR="+startup)
	if !settings.Find("id:settings.terminal.shellIntegration").Props.Checked {
		t.Fatal("shell integration is off by default")
	}
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	openNotifications := func() *nsgotest.Surface {
		return openSettingsSearchResult(t, app, "Notify when a terminal command finishes", "Notifications")
	}
	settings = openNotifications()
	const mode = "id:settings.notifications.terminal.completion"
	settings.Find(mode + " >> text:Long-running commands")
	const threshold = "id:settings.notifications.terminal.threshold >> role:spinbutton"
	if value := settings.Find(threshold).Text; value != "10" {
		t.Fatalf("default terminal threshold = %q", value)
	}
	replaceNumberSetting(settings, threshold, 1)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)

	app.Key("alt+f12")
	app.WaitUntil(uiWait, func() bool { return current.Load() != nil && strings.Contains(current.Load().Text(), "fixture-shell>") })
	t.Cleanup(func() {
		if t.Failed() {
			t.Logf("terminal fixture: %q", current.Load().Text())
		}
	})
	const balloon = "id:notifications.balloon"
	if app.Exists(balloon) {
		t.Fatal("starting the shell raised a notification")
	}
	hideTerminal := func() {
		app.Press("id:terminal.hide")
		app.WaitForGone("id:terminal-tool-window", uiWait)
	}
	run := func(command string) {
		term := current.Load()
		term.Paste(command)
		term.Send([]byte("\r"))
	}
	hideTerminal()
	run("sleep 1.1")
	app.WaitFor(balloon+` >> text:"Finished"`, uiWait)
	app.Press(balloon + " >> role:button Show")
	app.WaitFor("id:terminal-session-screen", uiWait)
	hideTerminal()
	run(`sh -c 'exit 7'`)
	app.WaitFor(balloon+` >> text:"Exited with code 7"`, uiWait)
	if app.Exists(balloon + ` >> text:"Finished"`) {
		t.Fatal("the next completion did not replace the same tab's previous notification")
	}
	settings = openNotifications()
	settings.Press(mode)
	settings.Press(`role:option "All commands"`)
	settings.Press("id:settings.apply")
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	run("true")
	app.WaitFor(balloon+` >> text:"Finished"`, uiWait)
	app.Press(balloon + " >> id:notifications.dismiss")
	app.WaitForGone(balloon, uiWait)
	run(`printf '\nINTERRUPT_READY\n'; sleep 30`)
	app.WaitUntil(uiWait, func() bool { return strings.Contains(current.Load().Text(), "\nINTERRUPT_READY") })
	current.Load().Send([]byte{3})
	app.WaitUntil(uiWait, func() bool { return strings.HasSuffix(strings.TrimSpace(current.Load().Text()), "fixture-shell>") })
	if app.Exists(balloon) {
		t.Fatal("an interrupted command raised a notification")
	}
	settings = openNotifications()
	settings.Press(mode)
	settings.Press(`role:option "Off"`)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	run(`printf '\nOFF_DONE\n'; sh -c 'exit 8'`)
	app.WaitUntil(uiWait, func() bool { return strings.Contains(current.Load().Text(), "\nOFF_DONE\nfixture-shell>") })
	if app.Exists(balloon + ` >> text:"Exited with code 8"`) {
		t.Fatal("Off raised a notification")
	}
	app.ChooseMenu("File", "Close Project")
	app.WaitFor("id:welcome", uiWait)
	select {
	case <-current.Load().Done():
	case <-time.After(uiWait):
		t.Fatal("closing the project left the terminal running")
	}
}
