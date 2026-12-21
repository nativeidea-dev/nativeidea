package workbench

import (
	"path/filepath"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"
)

func TestTitlebarPopups(t *testing.T) {
	root := filepath.Join(t.TempDir(), "Project")
	recent := filepath.Join(t.TempDir(), "上次项目")
	writeSearchFixture(t, root, "README.md", "# Project\n")
	writeSearchFixture(t, root, "go.mod", "module example.com/titlebar\n\ngo 1.24\n")
	writeSearchFixture(t, root, "main.go", "package main\n\nfunc main() {}\n")
	writeSearchFixture(t, recent, "README.md", "# Recent\n")
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w := newWorkbench(cx)
		if err := w.recent.Set([]string{recent}); err != nil {
			panic(err)
		}
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 760))
	const picker = "id:project-picker"
	const project = "id:project.menu"
	const search = "id:project-picker.search"
	const newProject = "id:project-picker.file.newProject"
	const gear = "id:appearance.menu"
	const coverage = "id:toolbar.run.coverage"
	app.WaitFor(project, uiWait)
	app.Press(project)
	app.WaitFor(picker+" >> text:Open Projects", uiWait)
	app.WaitFor(picker+" >> text:Recent Projects", uiWait)
	app.WaitUntil(uiWait, func() bool { return app.Find(search).Focused })
	app.Type(search, "上次")
	app.WaitFor(picker+" >> role:option 上次项目", uiWait)
	app.WaitForGone(newProject, uiWait)
	app.Key("Escape")
	app.WaitFor(newProject, uiWait)
	app.Key("Escape")
	app.WaitForGone(picker, uiWait)
	app.Press(project)
	app.Type(search, "Project")
	app.Submit(search)
	app.WaitForGone(picker, uiWait)

	app.Press(gear)
	panel := app.WaitFor("role:menu", uiWait).Bounds()
	button := app.Find(gear).Bounds()
	if panel.Origin.Y < button.Origin.Y+button.Size.Height {
		t.Fatalf("settings menu at %v overlaps the toolbar button at %v", panel, button)
	}
	app.Press("id:toolbar.theme")
	app.Press("id:toolbar.appearance.dark")
	app.WaitForGone("id:toolbar.theme", uiWait)
	app.Press(gear)
	app.Press("id:toolbar.keymap")
	app.Press("id:toolbar.keymap.configure")
	app.WaitUntil(uiWait, func() bool { return len(app.Surfaces()) == 2 })
	settings := app.Surface("index:1")
	settings.WaitFor("id:settings.keymap", uiWait)
	settings.Press("id:settings.cancel")
	waitSettingsWindowClosed(app)

	if app.Exists("id:run.coverage") {
		t.Fatal("coverage has a standalone titlebar button")
	}
	app.Press("id:run.more")
	app.WaitFor("id:toolbar.run.editConfigurations", uiWait)
	if app.Exists(coverage) {
		t.Fatal("coverage shown for a non-test configuration")
	}
	app.Key("Escape")
	app.Press("id:run.configurations")
	app.Press(`id:run-chooser >> role:option "go test ./..."`)
	app.Press("id:run.more")
	app.WaitFor(coverage, uiWait)
	app.Press("id:toolbar.run.editConfigurations")
	app.WaitFor("id:run-config-dialog", uiWait)
}
