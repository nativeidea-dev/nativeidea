package workbench

import (
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/nsgo-dev/nsgo/base/terminal"
	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestSettingsMarkdownCommands(t *testing.T) {
	t.Setenv("SHELL", "/bin/sh")
	root := t.TempDir()
	source := "# Setup\n\n```sh\n$ printf '\\nmarkdown-result:%s\\n' \"${PWD##*/}\" # fixture\n```\n"
	writeSearchFixture(t, root, "docs/README.md", source)
	var session atomic.Pointer[terminal.Terminal]
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		cx.Effect(func() {
			if tree := w.project.Get(); tree != nil {
				if tab := tree.terminals.active.Get(); tab != nil {
					session.Store(tab.terminal.Get())
				}
			}
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(findTestEnvironment), nsgotest.Size(960, 640))
	app.WaitFor("id:folder-entries >> text:docs", uiWait)
	app.DoublePress("id:folder-entries >> text:docs")
	app.WaitFor("id:folder-entries >> text:README.md", uiWait)
	app.DoublePress("id:folder-entries >> text:README.md")
	app.WaitFor("id:markdown-preview", uiWait)
	app.Press("id:" + markdownEditorID)
	const run = "id:markdown.command.run"
	app.WaitFor(run, uiWait)

	runIn := func(menu, directory string, previous *terminal.Terminal) *terminal.Terminal {
		t.Helper()
		app.Press(run)
		chooseWorkbenchMenu(app, menu)
		app.WaitUntil(uiWait, func() bool {
			active := session.Load()
			return active != nil && active != previous && strings.Contains(active.Text(), "\nmarkdown-result:"+directory+"\n")
		})
		return session.Load()
	}
	first := runIn("Run from Project Root Directory", filepath.Base(root), nil)
	settings := openSettingsPage(t, app, "Markdown")
	const detect = "id:settings.markdown.commands"
	const directory = "id:settings.markdown.commandDirectory"
	settings.Press(detect)
	if !settings.Find(directory).Props.Disabled {
		t.Fatal("the working directory remained editable while command detection was off")
	}
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)
	app.Find(run)
	settings = openSettingsPage(t, app, "Markdown")
	settings.Press(directory)
	settings.Press("role:option Markdown file parent directory")
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
	runIn("Run in Terminal", "docs", first)
	settings = openSettingsPage(t, app, "Markdown")
	settings.Find(directory + " >> text:Markdown file parent directory")
	settings.Press(detect)
	settings.Press("id:settings.apply")
	app.WaitForGone(run, uiWait)
	settings.Press("id:settings.ok")
	waitSettingsWindowClosed(app)
}
