package workbench

import (
	"path/filepath"
	"strings"
	"testing"

	"github.com/nsgo-dev/nsgo/core"
	"github.com/nsgo-dev/nsgo/nsgotest"

	"github.com/nativeidea-dev/nativeidea/locales"
)

func TestTerminalFindEscapeIgnoredDuringIMEComposition(t *testing.T) {
	root := t.TempDir()
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		w.terminalPreferences.Update(func(p terminalPreferences) terminalPreferences {
			p.DisableIntegration = true
			return p
		})
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1120, 740))
	app.WaitFor("id:folder-entries", uiWait)

	app.Press("id:terminal.toggle")
	app.WaitFor("id:terminal-session", uiWait)
	app.RightClick("id:terminal-session")
	chooseWorkbenchMenu(app, "Find in Terminal")
	app.WaitFor("id:terminal.find.query", uiWait)

	app.Compose("id:terminal.find.query", "ceshi")
	app.Key("Escape")
	app.Settle()
	if !app.Exists("id:terminal.find") {
		t.Fatal("terminal find bar closed on Escape during active IME composition")
	}

	app.Commit("id:terminal.find.query", "测试")
	app.Key("Escape")
	app.WaitUntil(uiWait, func() bool { return !app.Exists("id:terminal.find") })
}

func TestNotebookCellTypingPreservesInputNodeAndFocus(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	nbJSON := `{"nbformat":4,"nbformat_minor":5,"metadata":{},"cells":[{"cell_type":"code","source":["x = 1"],"outputs":[],"metadata":{}}]}`
	writeSearchFixture(t, root, "demo.ipynb", nbJSON)

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1200, 800))
	app.WaitFor("id:folder-entries", uiWait)

	app.Post(func() {
		w.openFile(w.project.Get().root, "demo.ipynb", false)
	})
	app.WaitFor("id:jupyter.cell.0.source", uiWait)

	beforeID := app.Find("id:jupyter.cell.0.source").ID
	app.Type("id:jupyter.cell.0.source", " + 2")
	app.Settle()

	after := app.Find("id:jupyter.cell.0.source")
	if after.ID != beforeID {
		t.Fatalf("notebook cell input remounted on keystroke: node ID %d -> %d", beforeID, after.ID)
	}
	if !after.Focused {
		t.Fatal("notebook cell input lost focus after typing")
	}
	if !strings.Contains(after.Text, "x = 1 + 2") {
		t.Fatalf("notebook cell value = %q, want substring %q", after.Text, "x = 1 + 2")
	}
}

func TestProjectStructureArtifactTypingPreservesInputNode(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeSearchFixture(t, root, "go.mod", "module example.com/psdemo\n\ngo 1.24.2\n")
	writeSearchFixture(t, root, "main.go", "package main\nfunc main() {}\n")

	var w *workbench
	app := nsgotest.Start(t, func(cx *core.Scope) core.Node {
		cx.ProvideStorage(t.Name(), 0)
		cx.Storage().Clear()
		cx.SetLocale("en")
		w = newWorkbench(cx)
		openTrustedFixture(t, w, root)
		return w.view()
	}, nsgotest.Environment(core.Environment{OS: core.OSMacOS, Idiom: core.IdiomDesktop, Locale: "en"}), nsgotest.Size(1240, 800))
	app.WaitFor("id:folder-entries >> text:go.mod", uiWait)

	app.Key("mod+;")
	app.WaitFor("id:project-structure.nav.artifacts", uiWait)
	app.Press("id:project-structure.nav.artifacts")
	app.WaitFor("id:project-structure.artifacts.addJar", uiWait)
	app.Press("id:project-structure.artifacts.addJar")

	tr := locales.In("en")
	nameSel := `role:textbox "` + tr.ProjectStructureArtifactName() + `"`
	app.WaitFor(nameSel, uiWait)

	beforeID := app.Find(nameSel).ID
	app.Type(nameSel, "-v2")
	app.Settle()

	after := app.Find(nameSel)
	if after.ID != beforeID {
		t.Fatalf("artifact name input remounted on keystroke: node ID %d -> %d", beforeID, after.ID)
	}
	if !after.Focused {
		t.Fatal("artifact name input lost focus after typing")
	}
	if !strings.HasSuffix(after.Text, "-v2") {
		t.Fatalf("artifact name value = %q, want suffix -v2", after.Text)
	}
}
