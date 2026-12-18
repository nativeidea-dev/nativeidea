package workbench

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/resources"
)

func TestTerminalToolWindowLayoutAndMenus(t *testing.T) {
	if runtime.GOOS != "darwin" && runtime.GOOS != "linux" {
		t.Skip("uses a POSIX shell")
	}
	shell, err := exec.LookPath("zsh")
	if err != nil {
		t.Skip("requires Zsh")
	}
	t.Setenv("SHELL", shell)
	root := os.Getenv("NATIVEIDEA_TERMINAL_FIXTURE")
	if root == "" {
		root = t.TempDir()
		writeSearchFixture(t, root, "README.md", "# Terminal fixture\n")
	}
	startup := t.TempDir()
	writeSearchFixture(t, startup, ".zshrc", "PROMPT='fixture-shell> '\nRPROMPT=''\n")
	if nsgotest.Target() == "macos" {
		for _, name := range []string{"Inter.ttf", "JetBrainsMono.ttf", "NativeIDEAMono.ttf"} {
			data, err := resources.Fonts.ReadFile("fonts/" + name)
			if err != nil {
				t.Fatal(err)
			}
			if err := nsgotest.RegisterFont(data); err != nil {
				t.Fatal(err)
			}
		}
	}
	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("zh-Hans")
		w = newWorkbench(cx)
		w.setAppearance(islandsDark)
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.ShellPath = shell
			return p
		})
		w.terminalProjects.Set(map[string]terminalProjectPreferences{root: {Environment: "ZDOTDIR=" + startup}})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(1200, 760), nsgotest.PendingAlerts())
	const (
		panel   = "id:terminal-tool-window"
		header  = "id:terminal.header"
		tab     = "id:terminal.tab"
		screen  = "id:terminal-session-screen"
		menu    = "id:" + popupMenuID
		presets = "id:terminal.presets"
	)
	app.WaitFor("id:terminal.toggle", uiWait)
	app.Press("id:terminal.toggle")
	app.WaitFor(tab+" >> text:本地", uiWait)
	app.WaitFor(screen, uiWait)
	var original *terminal.Terminal
	app.Post(func() { original = w.project.Get().terminals.active.Get().terminal.Get() })
	app.WaitUntil(uiWait, func() bool { return original != nil && strings.Contains(original.Text(), "fixture-shell>") })
	if title := app.Find("id:terminal.title"); title.Text != "终端" {
		t.Fatalf("terminal title = %q", title.Text)
	}
	place := func(id string) core.Bounds { return app.Find(id).Bounds() }
	if place(header).Size.Height != 40 || place(screen).Origin.X != place(panel).Origin.X+8 ||
		place(screen).Origin.Y != place(header).Origin.Y+place(header).Size.Height+6 {
		t.Fatal("the session grid and header have different insets from the reference")
	}
	if place(tab).Origin.X > place("id:terminal.close").Origin.X ||
		place("id:terminal.close").Origin.X >= place("id:terminal.new").Origin.X ||
		place("id:terminal.new").Origin.X >= place(presets).Origin.X {
		t.Fatal("the terminal tab, close, add and session picker are out of order")
	}
	if nsgotest.Target() == "macos" {
		app.Screenshot("terminal-dark-zh")
	}
	app.Press(presets)
	app.WaitFor(menu+" >> label:zsh", uiWait)
	if len(app.PopupMenu) != 0 {
		t.Fatal("the predefined sessions opened a platform menu")
	}
	if nsgotest.Target() == "macos" {
		app.Screenshot("terminal-presets-dark-zh")
	}
	app.Key("Escape")
	app.RightClick(screen)
	copy := app.WaitFor(menu+" >> label:复制", uiWait)
	if !copy.Props.Disabled {
		t.Fatal("Copy is enabled with no terminal selection")
	}
	if nsgotest.Target() == "macos" {
		app.Screenshot("terminal-context-dark-zh")
	}
	chooseWorkbenchMenu(app, "在终端中查找")
	const query = "id:terminal.find.query"
	app.WaitFor(query, uiWait)
	app.Type(query, "fixture-shell")
	app.WaitUntil(uiWait, func() bool { return original.SearchStatus().Total == 1 })
	app.Key("Escape")
	app.WaitForGone(query, uiWait)

	app.RightClick(tab)
	chooseWorkbenchMenu(app, "重命名会话…")
	app.WaitFor("id:terminal.rename.name", uiWait)
	app.Focus("id:terminal.rename.name")
	app.Clear("id:terminal.rename.name")
	cleared := app.Find("id:terminal.rename.name").Text
	app.Type("id:terminal.rename.name", "Build shell")
	if got := app.Find("id:terminal.rename.name").Text; got != "Build shell" {
		t.Fatalf("terminal rename draft = %q after clear %q", got, cleared)
	}
	app.Key("Enter")
	app.WaitFor(tab+" >> text:Build shell", uiWait)
	app.RightClick(screen)
	chooseWorkbenchMenu(app, "向右拆分")
	const split = "id:terminal.split"
	app.WaitFor(split, uiWait)
	app.WaitFor(tab+" >> text:本地 (2)", uiWait)
	app.WaitUntil(uiWait, func() bool { return len(app.Query(screen)) == 2 })
	left, right := app.Query(screen)[0].Bounds(), app.Query(screen)[1].Bounds()
	if left.Origin.X+left.Size.Width > right.Origin.X {
		t.Fatalf("terminal split bounds = %v and %v", left, right)
	}
	app.RightClick(tab + " >> text:本地 (2)")
	chooseWorkbenchMenu(app, "取消拆分")
	app.WaitForGone(split, uiWait)
	app.Press(tab + " >> text:Build shell")
	app.RightClick(tab + " >> text:Build shell")
	chooseWorkbenchMenu(app, "移至编辑器")
	const editorTab = "id:tab-bar >> role:tab Build shell"
	const editorScreen = "id:editor-island >> " + screen
	app.WaitFor(editorTab, uiWait)
	app.WaitFor(editorScreen, uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find("id:editor-island >> id:terminal-session >> label:终端").Focused })
	app.Key("p")
	app.Key("w")
	app.Key("d")
	app.Key("Enter")
	canonical, err := filepath.EvalSymlinks(root)
	if err != nil {
		t.Fatal(err)
	}
	app.WaitUntil(uiWait, func() bool { return strings.Contains(original.Text(), "\n"+canonical+"\n") })
	app.RightClick(editorTab)
	chooseWorkbenchMenu(app, "移至终端")
	app.WaitForGone(editorTab, uiWait)
	app.WaitFor(panel+" >> "+screen, uiWait)
	app.Post(func() {
		if got := w.project.Get().terminals.active.Get().terminal.Get(); got != original {
			t.Error("moving the session replaced the original PTY")
		}
	})
	app.Press(presets)
	chooseWorkbenchMenu(app, "zsh")
	app.WaitFor(tab+" >> text:zsh", uiWait)
	app.Post(func() {
		w.cx.SetLocale("en")
		w.setAppearance(islandsLight)
	})
	app.WaitUntil(uiWait, func() bool { return app.Find("id:terminal.title").Text == "Terminal" })
	if got := app.Find(panel).Style.Background; got != core.RGB(0xffffff) {
		t.Fatalf("light terminal surface = %#x", got)
	}
	if nsgotest.Target() == "macos" {
		app.Screenshot("terminal-light")
	}

	// Exercise the SSH launch through an executable that reports its arguments.
	directory := t.TempDir()
	writeSearchFixture(t, directory, "ssh", "#!/bin/sh\nprintf '%s\\n' \"$@\"\nsleep 30\n")
	ssh := filepath.Join(directory, "ssh")
	if err := os.Chmod(ssh, 0700); err != nil {
		t.Fatal(err)
	}
	app.Post(func() { w.project.Get().terminals.ssh.Set(ssh) })
	app.Press(presets)
	chooseWorkbenchMenu(app, "SSH Session…")
	const host = "id:terminal.ssh.host"
	const connect = "id:terminal.ssh.connect"
	app.WaitFor(host, uiWait)
	app.Type(host, "-oProxyCommand=wrong")
	if !app.Find(connect).Props.Disabled {
		t.Fatal("the SSH chooser accepted an option in place of a host")
	}
	app.Clear(host)
	app.Type(host, "dev@fixture-host")
	app.Press(connect)
	app.WaitForGone(host, uiWait)
	app.WaitFor(tab+" >> text:dev@fixture-host", uiWait)
	app.WaitFor(screen, uiWait)
	var connection *terminal.Terminal
	app.Post(func() { connection = w.project.Get().terminals.active.Get().terminal.Get() })
	t.Cleanup(func() {
		if t.Failed() && connection != nil {
			t.Logf("SSH executable output = %q", connection.Text())
		}
	})
	app.WaitUntil(uiWait, func() bool {
		return connection != nil && strings.Contains(connection.Text(), "-t\n--\ndev@fixture-host")
	})
}
